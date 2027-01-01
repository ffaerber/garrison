package home

// Share links: a person of a unit makes a link that opens one of its apps
// for whoever has it, without an account, as a guest (internal/door,
// docs/sharing.md). Only a person makes one, here: agents have no tool for
// it, and lead to the app's page.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/door"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/health"
	"garrison/control-plane/internal/stack"
)

// How many days a link works: unless said otherwise, and at most.
const (
	linkDays    = 7
	maxLinkDays = 90
)

// linkView is a link that works, as the app's page lists it.
type linkView struct {
	ID      int64  `json:"id"`
	By      string `json:"by"`
	At      string `json:"at"`
	Expires string `json:"expires"`
	File    string `json:"file,omitempty"` // all it opens, in the unit's library
}

const linkTime = "2006-01-02T15:04:05Z"

// mayShare tells whether v may make and take back links of a: a person of
// its unit or a root admin, for a main environment behind the sign-in. What
// is open already needs none, and the platform is never shared.
func mayShare(v events.Visibility, a health.App) bool {
	return a.Unit != agents.PlatformUnit && a.Environment == stack.MainEnvironment && (a.Access == health.AccessPeople || a.Access == health.AccessUnit) && (v.All || v.Members[a.Unit])
}

// linksOf are the links that work, by <unit>/<app>. Without the database
// the apps are listed all the same.
func (s *Server) linksOf(ctx context.Context, v events.Visibility) map[string][]linkView {
	if s.Links == nil {
		return nil
	}
	open, err := s.Links.OpenLinks(ctx)
	if err != nil {
		log.Printf("home: links: %v", err)
		return nil
	}
	out := map[string][]linkView{}
	for _, l := range open {
		if v.All || v.Members[l.Unit] {
			out[l.Unit+"/"+l.App] = append(out[l.Unit+"/"+l.App], linkView{ID: l.ID, By: l.By, At: l.At.UTC().Format(linkTime), Expires: l.Expires.UTC().Format(linkTime), File: l.File})
		}
	}
	return out
}

// libraryFile is the path of a file in the unit's library as a person or an
// agent wrote it: agents see the library at /data/media. "" for none.
func libraryFile(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	clean := strings.TrimPrefix(path.Clean("/"+p), "/")
	clean = strings.TrimPrefix(clean, "data/media/")
	if len(p) > 1000 || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) || slices.Contains(strings.Split(p, "/"), "..") || clean == "" || clean == "data/media" {
		return "", refusal{http.StatusBadRequest, "Name one file of the library, such as videos/strawberries.mp4."}
	}
	return clean, nil
}

// share makes a link that opens the environment stack of unit for days
// days, or with file that one file of its library alone, and says until
// when.
func (s *Server) share(ctx context.Context, v events.Visibility, unit, stackName string, days int, file string) (string, time.Time, error) {
	if days == 0 {
		days = linkDays
	}
	if days < 1 || days > maxLinkDays {
		return "", time.Time{}, refusal{http.StatusBadRequest, fmt.Sprintf("A link works for 1 to %d days.", maxLinkDays)}
	}
	file, err := libraryFile(file)
	if err != nil {
		return "", time.Time{}, err
	}
	apps, err := s.Apps.Apps(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	i := slices.IndexFunc(apps, func(a health.App) bool { return a.Unit == unit && a.Stack == stackName && SeesApp(v, a.Unit) })
	if i < 0 {
		return "", time.Time{}, refusal{http.StatusNotFound, "There is no such app."}
	}
	a := apps[i]
	switch {
	case !(v.All || v.Members[unit]) || unit == agents.PlatformUnit:
		return "", time.Time{}, refusal{http.StatusForbidden, "Only the people of " + unit + ", and root admins, share its apps."}
	case a.Environment != stack.MainEnvironment:
		return "", time.Time{}, refusal{http.StatusBadRequest, "Only the app itself is shared, not its " + a.Environment + " environment."}
	case !mayShare(v, a):
		return "", time.Time{}, refusal{http.StatusBadRequest, a.App + " is open without an account from Garrison already: send its address."}
	case file != "" && !a.Files:
		return "", time.Time{}, refusal{http.StatusBadRequest, a.App + " is no file browser: a link to one file is made on the unit's file browser."}
	case len(a.Hosts) == 0:
		return "", time.Time{}, refusal{http.StatusBadRequest, a.App + " has no address yet."}
	}
	now := s.now()
	until := now.Add(time.Duration(days) * 24 * time.Hour)
	token, hash := door.NewToken()
	if _, err := s.Links.MakeLink(ctx, events.AppLink{Hash: hash, Unit: unit, App: a.App, Hosts: a.Hosts, By: v.Person, At: now, Expires: until, File: file}); err != nil {
		return "", time.Time{}, fmt.Errorf("The link could not be made: %w", err)
	}
	what, at := unit+"/"+a.App, door.LinkPath
	if file != "" {
		what, at = "the file "+file+" of "+unit, door.FilePath
	}
	s.recordLink(ctx, v, unit, fmt.Sprintf("%s shared %s by a link: whoever has it opens it without an account until %s", v.Person, what, until.UTC().Format("2 January 2006")))
	// The page's own address: the shortest, which the apps list first.
	host := s.ownFirst(a.Hosts)[0]
	if page := a.App + "." + unit + "." + s.Domain; a.App != stack.WebApp && stack.Within(host, s.Domain) && slices.Contains(a.Hosts, page) {
		host = page
	}
	return "https://" + host + at + token, until, nil
}

// unshare takes the link id back.
func (s *Server) unshare(ctx context.Context, v events.Visibility, id int64) error {
	open, err := s.Links.OpenLinks(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(open, func(l events.AppLink) bool { return l.ID == id && (v.All || v.Members[l.Unit]) })
	if i < 0 {
		return refusal{http.StatusNotFound, "There is no such link."}
	}
	if err := s.Links.EndLink(ctx, id); err != nil {
		return err
	}
	what := open[i].Unit + "/" + open[i].App
	if open[i].File != "" {
		what = "the file " + open[i].File + " of " + open[i].Unit
	}
	s.recordLink(ctx, v, open[i].Unit, v.Person+" took back a link to "+what)
	return nil
}

func (s *Server) recordLink(ctx context.Context, v events.Visibility, unit, title string) {
	s.Events.Record(ctx, events.Event{Source: events.SourceHome, Kind: events.KindPeople, Status: events.StatusOK,
		Unit: unit, Audience: events.AudienceMembers, Actor: v.Person, StartedBy: v.Person, Title: title,
		Link: "https://app.garrison." + s.Domain + "/apps"})
}

func (s *Server) apiShare(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Days int    `json:"days"`
		File string `json:"file"`
	}
	if !readJSON(w, r, 4<<10, &in) {
		return
	}
	link, until, err := s.share(r.Context(), v, r.PathValue("unit"), r.PathValue("stack"), in.Days, in.File)
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]string{"link": link, "expires": until.UTC().Format(linkTime)})
}

func (s *Server) apiUnshare(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = s.unshare(r.Context(), v, id)
	} else {
		err = refusal{http.StatusNotFound, "There is no such link."}
	}
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ended": true})
}
