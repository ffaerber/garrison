// Package door is the sign-in check in front of the units' private apps
// (Traefik's middleware sso-app@file asks it about every request). It lets
// in two kinds of visitors: Garrison's people, whom the login proxy knows
// (every question about them is passed on to it, and its answer back), and
// guests, who opened a share link (events.AppLink) of that one app
// (docs/sharing.md).
//
// A link leads to the app's own address, /.garrison/link/<token>. The door
// answers it itself: it gives the browser a cookie with a random identity
// for this app, signed, and sends it on to the app. Nothing about a guest is
// stored. The app gets a guest's id in the headers it gets a person's name
// in, so one written for signed-in people works for guests.
package door

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

const (
	// LinkPath is where an app's share links lead, before the token.
	LinkPath = "/.garrison/link/"
	// FilePath is where a link to one file leads, before the token
	// (gate.FilePath).
	FilePath = "/.garrison/file/"
	// FileHeader names that file to the app behind, in the unit's library,
	// escaped as a path. Traefik takes it from the door alone.
	FileHeader = "X-Garrison-File"
	// GuestPrefix starts every guest's id. The rest is random and the
	// door's own, so no guest can be someone else.
	GuestPrefix = "guest-"
	// GuestHeader has the name a guest goes by; only guests have it.
	GuestHeader = "X-Garrison-Guest"
	// KeepGuest is how long a browser stays the same guest of an app after
	// it last opened a link of it.
	KeepGuest = 90 * 24 * time.Hour

	// KeepPlayer is how long a player of the agents' tool play stays one.
	KeepPlayer = 15 * time.Minute

	cookiePrefix = "_garrison_guest_"
	playerApp    = "player"        // in a player's cookie, in place of the app
	playing      = -1              // and in place of the link
	peopleCookie = "_oauth2_proxy" // the login proxy's session, whole or in parts
	fresh        = 3 * time.Second // how long the open links are not read again
	// again is how long they are not when a link is not among them: it may
	// have been made a moment ago, so its visitor waits for the next read.
	again = 250 * time.Millisecond
)

// Door answers Traefik's forwardAuth.
type Door struct {
	Links  events.Links
	SSO    *url.URL // the login proxy
	Key    []byte   // signs the guests' cookies
	Domain string
	Now    func() time.Time
	// SSOPublic is the login proxy of the realm public, asked at the path
	// /public for the apps with signin: public at an own domain; may be nil.
	SSOPublic *url.URL
	// Domains are the units' own domains in use (own.go); nil: none.
	Domains func(context.Context) ([]Own, error)
	// People tells whether a person is in a unit, or a root admin (unit.go);
	// nil: nobody opens the apps for a unit's people but by a link.
	People func(ctx context.Context, unit, name string) (bool, error)

	// pause waits; nil: time passes as it does. Tests move their clock.
	pause func(context.Context, time.Duration)

	client http.Client
	once   sync.Once

	mu   sync.Mutex
	at   time.Time
	open []events.AppLink

	owned   owned
	tickets tickets
}

// NewToken is a new link's token and the hash that is kept of it.
func NewToken() (token, hash string) {
	b := make([]byte, 16)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// KeyFrom is the key of the guests' cookies, from the admin password.
func KeyFrom(password string) []byte {
	m := hmac.New(sha256.New, []byte(password))
	m.Write([]byte("garrison guests v1"))
	return m.Sum(nil)
}

func (d *Door) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// links are the open links to apps. Those to one file are no way into the
// app: only openFile knows them.
func (d *Door) links(ctx context.Context) ([]events.AppLink, error) {
	all, err := d.allLinks(ctx, fresh)
	return slices.DeleteFunc(all, func(l events.AppLink) bool { return l.File != "" }), err
}

// allLinks are the open links, as they were at most age ago: one taken back
// stops working within fresh. An error is an error: nobody gets in on what
// was true before.
func (d *Door) allLinks(ctx context.Context, age time.Duration) ([]events.AppLink, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.at.IsZero() || now.Sub(d.at) >= age {
		open, err := d.Links.OpenLinks(ctx)
		if err != nil {
			return nil, err
		}
		d.open, d.at = open, now
	}
	return slices.DeleteFunc(slices.Clone(d.open), func(l events.AppLink) bool { return !l.Open(now) }), nil
}

func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Header.Get("X-Forwarded-Host"))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == d.address() {
		d.atHome(w, r)
		return
	}
	own, err := d.ownOf(r.Context(), host)
	if err != nil {
		d.unanswered(w, err)
		return
	}
	// Only the path counts, never a query that names one.
	p, query, _ := strings.Cut(r.Header.Get("X-Forwarded-Uri"), "?")
	rl := d.people()
	if r.URL.Path == "/public" {
		// Asked so at own domains alone, and no share link opens these.
		if own == nil || d.SSOPublic == nil {
			http.Error(w, "no such address", http.StatusForbidden)
			return
		}
		rl = d.public()
	}
	if own != nil && p == SigninPath {
		d.back(w, r, rl, *own, host, query)
		return
	}
	// Links, guests and units know an app by its host at the installation's
	// domain, wherever it is opened.
	at := host
	if own != nil {
		at = own.hostOf(host, d.Domain)
	}
	// askFor lets a person in whom may lets, if it is set, or whom refused
	// lets in if that is.
	askFor := func(may func(http.Header) bool, refused func()) {
		if own != nil {
			d.askAtOwn(w, r, rl, *own, host, may, refused)
			return
		}
		d.ask(w, r, may, refused)
	}
	// ask lets in the people the app is for.
	ask := func() { askFor(nil, nil) }
	if r.URL.Path == UnitPath {
		ask = func() { askFor(func(answer http.Header) bool { return d.inUnit(w, r, d.unitAt(at), answer) }, nil) }
	}
	if rl.name == "public" {
		ask()
		return
	}
	person := isPerson(r)
	if own != nil {
		id, _ := d.session(r, rl, *own)
		person = id != "" || r.Header.Get("Authorization") != ""
	}
	if token, ok := strings.CutPrefix(p, LinkPath); ok {
		d.openLink(w, r, host, at, own, token)
		return
	}
	if rest, ok := strings.CutPrefix(p, FilePath); ok {
		token, _, _ := strings.Cut(rest, "/")
		d.openFile(w, r, at, token)
		return
	}
	if g, ok := d.player(r, at); ok && own == nil {
		welcome(w, g)
		return
	}
	g, known := d.guest(r, at)
	if !known {
		ask()
		return
	}
	links, err := d.links(r.Context())
	if err != nil {
		log.Printf("door: the links cannot be read: %v", err)
		http.Error(w, "whether your link still works cannot be checked right now; try again in a moment", http.StatusServiceUnavailable)
		return
	}
	in := slices.ContainsFunc(links, func(l events.AppLink) bool {
		return l.ID == g.link && l.Unit == g.unit && l.App == g.app && slices.Contains(l.Hosts, at)
	})
	switch {
	case in && person:
		// Someone with an account opened a link too: they are themselves
		// while their session holds, and the link opens it to them too.
		askFor(nil, func() { welcome(w, g) })
	case in:
		welcome(w, g)
	case g.link != 0 && !person && strings.Contains(r.Header.Get("Accept"), "text/html"):
		// Its link ended. Said once: the browser stays the same guest, for
		// a new link, and the next page is the sign-in's.
		g.link = 0
		http.SetCookie(w, d.cookie(host, own, g))
		ended(w)
	default:
		ask()
	}
}

// find is the open link of token that opens at, to an app or to a file. It
// says no only by what was read after it was asked: made before, the link is
// found. However many made-up ones come, they share a read.
func (d *Door) find(ctx context.Context, token, at string, file bool) (events.AppLink, bool, error) {
	hash := hashToken(token)
	asked := d.now()
	for _, age := range []time.Duration{fresh, again} {
		if age == again {
			d.mu.Lock()
			last := d.at
			d.mu.Unlock()
			if last.After(asked) {
				break
			}
			if wait := again - asked.Sub(last); wait > 0 {
				d.sleep(ctx, wait)
			}
		}
		links, err := d.allLinks(ctx, age)
		if err != nil {
			return events.AppLink{}, false, err
		}
		for _, l := range links {
			if l.Hash == hash && (l.File != "") == file && slices.Contains(l.Hosts, at) {
				return l, true, nil
			}
		}
	}
	return events.AppLink{}, false, nil
}

func (d *Door) sleep(ctx context.Context, t time.Duration) {
	if d.pause != nil {
		d.pause(ctx, t)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(t):
	}
}

// openLink answers a link's own address on host, which stands for at.
func (d *Door) openLink(w http.ResponseWriter, r *http.Request, host, at string, own *Own, token string) {
	l, ok, err := d.find(r.Context(), strings.TrimSuffix(token, "/"), at, false)
	if err != nil {
		log.Printf("door: the links cannot be read: %v", err)
		http.Error(w, "the link cannot be checked right now; try again in a moment", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		ended(w)
		return
	}
	g, known := d.guestOf(r, l.Unit, l.App)
	if !known {
		b := make([]byte, 10)
		rand.Read(b)
		g = guest{id: hex.EncodeToString(b), unit: l.Unit, app: l.App}
	}
	g.link = l.ID
	http.SetCookie(w, d.cookie(host, own, g))
	away(w, "https://"+host+"/")
}

// openFile lets whoever has the link to one file pass to it at at, the file
// browser's address, and names the file there; the gate in front of the file
// browser hands out that file and nothing else (internal/gate).
func (d *Door) openFile(w http.ResponseWriter, r *http.Request, at, token string) {
	if m := r.Header.Get("X-Forwarded-Method"); m != "" && m != http.MethodGet && m != http.MethodHead {
		http.Error(w, "a link only shows its file", http.StatusMethodNotAllowed)
		return
	}
	l, ok, err := d.find(r.Context(), token, at, true)
	if err != nil {
		log.Printf("door: the links cannot be read: %v", err)
		http.Error(w, "the link cannot be checked right now; try again in a moment", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		ended(w)
		return
	}
	w.Header().Set(FileHeader, url.PathEscape(l.File))
	w.WriteHeader(http.StatusOK)
}

// ask passes the question on to the login proxy and gives its answer, or
// calls refused if it has no session for the visitor. may, if set, looks at
// whom it knows, and answers those itself who may not pass.
func (d *Door) ask(w http.ResponseWriter, r *http.Request, may func(http.Header) bool, refused func()) {
	resp, err := d.question(r, d.people(), "", "", nil)
	if err != nil {
		d.unanswered(w, err)
		return
	}
	defer resp.Body.Close()
	if refused != nil && resp.StatusCode/100 != 2 {
		refused()
		return
	}
	if may != nil && resp.StatusCode/100 == 2 {
		// A session the login proxy renewed is the browser's either way.
		renewed := resp.Header.Values("Set-Cookie")
		w.Header()["Set-Cookie"] = renewed
		if !may(resp.Header) {
			return
		}
	}
	relay(w, resp)
}

// relay gives the login proxy's answer as it is.
func relay(w http.ResponseWriter, resp *http.Response) {
	for k, vs := range resp.Header {
		if k != "Connection" && k != "Content-Length" && k != "Transfer-Encoding" {
			w.Header()[k] = vs
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func (d *Door) unanswered(w http.ResponseWriter, err error) {
	log.Printf("door: the sign-in: %v", err)
	http.Error(w, "the sign-in does not answer right now; try again in a moment", http.StatusServiceUnavailable)
}

// question asks rl's login proxy about the request r. With host, it is
// asked as for host and uri, with the session cookies given in place of r's.
func (d *Door) question(r *http.Request, rl realm, host, uri string, session map[string]string) (*http.Response, error) {
	d.once.Do(func() {
		d.client = http.Client{Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	})
	q, err := http.NewRequestWithContext(r.Context(), r.Method, rl.sso.String(), nil)
	if err != nil {
		return nil, err
	}
	q.Header = r.Header.Clone()
	for _, h := range []string{"Connection", "Upgrade", "Content-Length", "Transfer-Encoding", "Te", "Trailer", "Keep-Alive", "Accept-Encoding"} {
		q.Header.Del(h)
	}
	if host != "" {
		q.Header.Set("X-Forwarded-Host", host)
		q.Header.Set("X-Forwarded-Uri", uri)
		q.Header.Set("X-Forwarded-Proto", "https")
		q.Header.Del("Cookie")
		if len(session) > 0 {
			q.Header.Set("Cookie", cookieHeader(session))
		}
	}
	return d.client.Do(q)
}

// isPerson tells whether the request carries something the login proxy may
// know: a session of its own, or an access token (an agent's browser).
func isPerson(r *http.Request) bool {
	return r.Header.Get("Authorization") != "" ||
		slices.ContainsFunc(r.Cookies(), func(c *http.Cookie) bool { return strings.HasPrefix(c.Name, peopleCookie) })
}

// guest is what a guest's cookie says.
type guest struct {
	id        string
	unit, app string
	link      int64 // the link they came in by last; 0 once it was said that it ended
}

func (d *Door) sign(payload string) string { return sign(d.Key, payload) }

func sign(key []byte, payload string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// cookie keeps g in the browser: for all of its unit's addresses, as an
// app's back end has one of its own (api.<unit>.<domain>); at an own domain
// for all of that.
func (d *Door) cookie(host string, own *Own, g guest) *http.Cookie {
	payload := strings.Join([]string{g.id, g.unit, g.app, strconv.FormatInt(g.link, 10), strconv.FormatInt(d.now().Add(KeepGuest).Unix(), 10)}, ".")
	c := &http.Cookie{Name: cookiePrefix + g.app, Value: payload + "." + d.sign(payload), Path: "/", MaxAge: int(KeepGuest / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if unit := g.unit + "." + d.Domain; host == unit || strings.HasSuffix(host, "."+unit) {
		c.Domain = unit
	}
	if own != nil {
		c.Domain = own.Domain
	}
	return c
}

// PlayerCookie makes a new player for the agents' tool play: a cookie, by
// name and value, with which a browser is a guest of the unit's private apps
// for KeepPlayer, without a link. Only who holds the key can make one: the
// gateway, which puts it into its own Chrome alone, where an agent gets in
// with its account anyway. So nothing is opened to anyone.
func PlayerCookie(key []byte, unit string, now time.Time) (name, value, id string) {
	b := make([]byte, 10)
	rand.Read(b)
	id = hex.EncodeToString(b)
	payload := strings.Join([]string{id, unit, playerApp, strconv.Itoa(playing), strconv.FormatInt(now.Add(KeepPlayer).Unix(), 10)}, ".")
	return cookiePrefix + playerApp, payload + "." + sign(key, payload), id
}

// player is the player a browser is at host, an address of their unit.
func (d *Door) player(r *http.Request, host string) (guest, bool) {
	for _, c := range r.Cookies() {
		if g, ok := d.read(c); ok && g.link == playing && stack.Within(host, g.unit+"."+d.Domain) {
			return g, true
		}
	}
	return guest{}, false
}

// read is the guest of a cookie, if the door signed it and it still holds.
func (d *Door) read(c *http.Cookie) (guest, bool) {
	app, ok := strings.CutPrefix(c.Name, cookiePrefix)
	f := strings.Split(c.Value, ".")
	if !ok || len(f) != 6 || !hmac.Equal([]byte(d.sign(strings.Join(f[:5], "."))), []byte(f[5])) || f[2] != app {
		return guest{}, false
	}
	link, err := strconv.ParseInt(f[3], 10, 64)
	until, err2 := strconv.ParseInt(f[4], 10, 64)
	if err != nil || err2 != nil || d.now().Unix() >= until {
		return guest{}, false
	}
	return guest{id: f[0], unit: f[1], app: app, link: link}, true
}

// guestOf is who the browser is as a guest of the app.
func (d *Door) guestOf(r *http.Request, unit, app string) (guest, bool) {
	for _, c := range r.Cookies() {
		if g, ok := d.read(c); ok && g.link != playing && g.unit == unit && g.app == app {
			return g, true
		}
	}
	return guest{}, false
}

// guest is who the browser is as a guest at host. A unit's apps share its
// addresses' cookies, so it may be the guest of several: the one whose link
// opens host counts, or else, for host's own app, one whose link ended.
func (d *Door) guest(r *http.Request, host string) (guest, bool) {
	var found []guest
	for _, c := range r.Cookies() {
		if g, ok := d.read(c); ok && g.link != playing {
			found = append(found, g)
		}
	}
	if len(found) == 0 {
		return guest{}, false
	}
	links, err := d.links(r.Context())
	if err != nil {
		return found[0], true // ServeHTTP says that it cannot be checked
	}
	for _, g := range found {
		if slices.ContainsFunc(links, func(l events.AppLink) bool { return l.ID == g.link && slices.Contains(l.Hosts, host) }) {
			return g, true
		}
	}
	for _, g := range found {
		if own := g.app + "." + g.unit + "." + d.Domain; host == own || (g.app == "web" && host == g.unit+"."+d.Domain) {
			return g, true
		}
	}
	return guest{}, false
}

// welcome lets a guest in, named to the app as the login proxy names people.
func welcome(w http.ResponseWriter, g guest) {
	h := w.Header()
	h.Set("X-Auth-Request-User", GuestPrefix+g.id)
	h.Set("X-Auth-Request-Preferred-Username", GuestPrefix+g.id)
	h.Set(GuestHeader, NameOf(g.id))
	w.WriteHeader(http.StatusOK)
}

var (
	kinds   = []string{"Bright", "Brave", "Calm", "Clever", "Curious", "Gentle", "Happy", "Jolly", "Lucky", "Merry", "Nimble", "Quick", "Quiet", "Sunny", "Swift", "Witty"}
	animals = []string{"Badger", "Beaver", "Crane", "Deer", "Falcon", "Fox", "Hare", "Hedgehog", "Heron", "Lynx", "Marten", "Otter", "Owl", "Robin", "Seal", "Wren"}
)

// NameOf is the name a guest goes by until they pick one in the app, always
// the same for an id. Two guests may have the same: the id tells them apart.
func NameOf(id string) string {
	h := sha256.Sum256([]byte(id))
	return kinds[h[0]%16] + " " + animals[h[1]%16]
}

// ended is the page of a link that does not work any more. Traefik gives it
// to the browser because its status is not a yes.
func ended(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusGone)
	fmt.Fprintf(w, page, html.EscapeString("This link does not work any more"),
		`<p>It ran out, or whoever sent it took it back. Ask them for a new one.</p><p><a href="/">I have an account here</a></p>`)
}

// page is a page of the door's own: its title, and what it says, as HTML.
const page = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>%[1]s</title>
<style>body{font:18px/1.5 system-ui,sans-serif;max-width:32rem;margin:20vh auto;padding:0 1.5rem;color:#222;background:#fafafa}@media(prefers-color-scheme:dark){body{color:#eee;background:#181818}a{color:#9cf}}</style>
<h1>%[1]s</h1>%[2]s</html>`
