// Package home serves Garrison's API (api*.go, at api.garrison.<domain>) and, at the
// installation's domain, what stays there: the setup, links to join, a
// person's first visit, unit.md, and the feed as JSON and live (/api/...).
// Every page there sends people to the same page of the front end at
// app.garrison.<domain>. Traefik puts both behind the sign-in, which names the
// person in a header; each person sees only what they may read.
package home

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/storage"
)

// UserHeader names the person; the sign-in in front sets it, replacing
// whatever the browser sent.
const UserHeader = "X-Auth-Request-Preferred-Username"

// Access says what a person may see.
type Access interface {
	Visibility(ctx context.Context, person string) (events.Visibility, error)
}

// Server serves the dashboard at the domain (Handler) and the API
// (APIHandler).
type Server struct {
	Events events.Store
	// hub tells the live streams of new events (stream.go), listening to
	// Events if it can, from the first stream on.
	hub     events.Hub
	hubOnce sync.Once
	Access  Access
	// Secrets, if set, backs the secrets page (secrets.Store).
	Secrets Secrets
	// Tokens, if set, backs a person's tokens for git (tokens.go).
	Tokens Tokens
	// Builds, if set, backs the builds of a change and a build's page
	// (builds.go).
	Builds Builds
	// Providers, if set with Secrets, backs the Models page, where root
	// admins add LLM providers and set their keys.
	Providers Providers
	// Changes, if set, backs the inbox and the changes, in the API.
	Changes Changes
	// Storage, if set, backs the Storage page: each machine's pools with
	// their drives, and where each volume is (internal/storage).
	Storage func(ctx context.Context) (storage.Report, error)
	// NewPool, if set, proposes a pool on unused disks of the report, as a
	// root admin; it answers the change's number in garrison/config.
	NewPool func(ctx context.Context, person string, rep storage.Report, ask storage.PoolAsk) (int, error)
	// Machine, if set, shows and updates the machine's own system.
	Machine Machine
	// Apps, if set, backs the Apps page and /api/apps: every address of
	// Garrison and its units' apps, as each person may see them.
	Apps Apps
	// Running, if set, says which agents work now (/api/running and the
	// API's /v1/running).
	Running Running
	// Chats with ChatAgents, if set, back the app's chats: a person's
	// private conversations with agents (apichat.go).
	Chats      events.Chats
	ChatAgents ChatAgents
	// Traces, if set, backs the Agents page: each agent's turns, step by
	// step, for those who may read their answers.
	Traces Traces
	// MergeWait is how long Approve and merge waits for the checks the
	// approval starts (garrison/approval); 0: 40 seconds.
	MergeWait time.Duration
	Domain    string
	Now       func() time.Time
	// Setup, if set, backs the setup at /setup, open with the token in
	// SetupTokenFile until a root admin and the providers are there.
	Setup          Setup
	SetupTokenFile string
	// App is the front end's address, where the dashboard's pages send
	// people (toApp); "": https://app.garrison.<domain>. Its pages are the
	// "pages" the fields below back, through the API.
	App string
	// PlatformUser is the platform's own account, which is no person.
	PlatformUser string
	// HTTP asks the LLM providers the setup tests; nil: a client of its own.
	HTTP *http.Client
	// People and Invites, if set, back the People page and /join: links
	// that make people or set their passwords, sent by hand.
	People  People
	Invites events.Invites
	// Links, if set, backs the share links of apps (sharing.go).
	Links events.Links
	// Domains, if set, backs the units' own domains on the Apps page.
	Domains Domains
	// Units, if set, backs the Units page: each unit's unit.md.
	Units UnitPages
	// Autonomy is who decides in a unit, and its switch on the unit's
	// page; nil: not shown.
	Autonomy Autonomy
	// Evals, if set, proposes a turn as an eval case, from the Agents page
	// ("Make this an eval", makeeval.go).
	Evals EvalProposer
	// Screens, if set, lists the apps' VMs and opens their screens.
	Screens Screens
	// Snapshots, if set, takes snapshots from the Apps page.
	Snapshots Snapshots
	// Shots, if set, serves the screenshots agents showed in a chat.
	Shots events.Shots
	// Push, if set, tells people on their phones and browsers of what is
	// new in their inbox (push.go); RunPush does it.
	Push *Push
	// Voice, if set, reads answers aloud and writes down what people say to
	// the agents (speech.go).
	Voice *Voice

	mu    sync.Mutex
	cache map[string]cached
	draft setupDraft
}

type cached struct {
	v  events.Visibility
	at time.Time
}

//go:embed page.html
var files embed.FS

// page holds the pages served here: the setup, a link to join and a
// person's first visit; every other page is the front end's.
var page = template.Must(template.ParseFS(files, "page.html"))

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Handler serves the installation's domain: the setup, /join, unit.md,
// the feed as JSON, and every other page as a redirect to the front end.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /setup", s.setupPage)
	mux.HandleFunc("POST /setup", s.setupPost)
	mux.HandleFunc("GET /join", s.joinPage)
	mux.HandleFunc("POST /join", s.joinPost)
	if s.Shots != nil {
		mux.Handle("GET /shots/{file}", s.signedIn(s.shotFile))
	}
	if s.Units != nil {
		mux.Handle("GET /u/{unit}", s.signedIn(s.unitMarkdown))
	}
	mux.Handle("GET /timeline", s.signedIn(s.timeline))
	mux.Handle("GET /api/events", s.signedIn(s.apiList))
	mux.Handle("GET /api/events/{id}", s.signedIn(s.apiEvent))
	mux.Handle("GET /api/stream", s.signedIn(s.stream))
	if s.Running != nil {
		mux.Handle("GET /api/running", s.signedIn(s.apiRunning))
	}
	if s.Apps != nil {
		mux.Handle("GET /api/apps", s.signedIn(s.apiApps))
	}
	if s.Traces != nil {
		mux.Handle("GET /api/runs/{id}", s.signedIn(s.apiTrace))
	}
	mux.HandleFunc("GET /api/", http.NotFound) // what is not served here
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	// Every other page is the front end's: the feed, a change, an event,
	// the inbox, units, apps, agents and their runs, people, secrets and
	// models, as links in chats and old messages still name them.
	mux.Handle("GET /", s.signedIn(s.toApp))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		h.ServeHTTP(w, r)
	})
}

type handler func(w http.ResponseWriter, r *http.Request, v events.Visibility)

func (s *Server) signedIn(h handler) http.Handler {
	return s.signedInOr(h, s.firstVisit)
}

// signedInOr is signedIn, with first for someone without an account yet.
func (s *Server) signedInOr(h handler, first func(w http.ResponseWriter, r *http.Request, who string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := r.Header.Get(UserHeader)
		if who == "" {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		v, err := s.visibility(r.Context(), who)
		if errors.Is(err, events.ErrNoAccount) {
			first(w, r, who)
			return
		}
		if err != nil {
			log.Printf("home: %s: %v", who, err)
			http.Error(w, "cannot tell what you may see right now; try again", http.StatusServiceUnavailable)
			return
		}
		h(w, r, v)
	})
}

// toApp sends a page to the same page in the front end (app): the
// dashboard's pages are its now. Someone without an account yet gets the
// first visit's page here instead (signedIn), which brings them back: the
// front end would send them here again. The setup, links to join,
// unit.md and the dashboard's own JSON stay here.
func (s *Server) toApp(w http.ResponseWriter, r *http.Request, _ events.Visibility) {
	path := r.URL.Path
	if path == "/u" {
		path = "/units"
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, s.app()+path, http.StatusFound)
}

// app is the front end's address: App, else app.garrison.<domain>.
func (s *Server) app() string {
	if s.App != "" {
		return s.App
	}
	return "https://app.garrison." + s.Domain
}

// firstVisit is the page for someone whose account in the Git server is
// not made yet, such as the first root admin right after the setup: the
// members sync makes it from Keycloak within a minute, and the page
// reloads until it is there.
func (s *Server) firstVisit(w http.ResponseWriter, r *http.Request, who string) {
	back := "https://garrison." + s.Domain + r.URL.RequestURI()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := page.ExecuteTemplate(w, "first", map[string]string{"Who": who, "Back": back, "Domain": s.Domain}); err != nil {
		log.Printf("home: first visit: %v", err)
	}
}

// visibility asks Access, at most every 20 seconds per person.
func (s *Server) visibility(ctx context.Context, who string) (events.Visibility, error) {
	s.mu.Lock()
	c, ok := s.cache[who]
	s.mu.Unlock()
	if ok && s.now().Sub(c.at) < 20*time.Second {
		return c.v, nil
	}
	v, err := s.Access.Visibility(ctx, who)
	if err != nil {
		return v, err
	}
	s.mu.Lock()
	if s.cache == nil {
		s.cache = map[string]cached{}
	}
	s.cache[who] = cached{v: v, at: s.now()}
	s.mu.Unlock()
	return v, nil
}

// query is the feed's filters (ns, view, q, after, before) as a query of
// what the person may see, and as the filters it took.
func query(r *http.Request, v events.Visibility) (events.Query, url.Values) {
	f := url.Values{}
	q := events.Query{Visibility: v, Limit: 60}
	if ns := r.URL.Query().Get("ns"); ns != "" {
		q.Unit = ns
		f.Set("ns", ns)
	}
	switch view := r.URL.Query().Get("view"); view {
	case "changes":
		q.Kinds = []string{events.KindPush, events.KindBranchCreated, events.KindBranchDeleted, events.KindRepoCreated, events.KindRepoDeleted,
			events.KindPROpened, events.KindPRUpdated, events.KindPRMerged, events.KindPRClosed, events.KindPRReopened, events.KindApproved, events.KindRejected, events.KindApprovalCheck, events.KindFilesCheck}
		f.Set("view", view)
	case "deploys":
		q.Kinds = []string{events.KindPipeline, events.KindDeploy, events.KindUndeploy, events.KindRestore, events.KindAlert}
		f.Set("view", view)
	case "agents":
		q.Sources = []string{events.SourceGateway, events.SourceAgents}
		f.Set("view", view)
	case "lessons":
		q.Kinds = []string{events.KindLesson}
		f.Set("view", view)
	case "problems":
		q.Problems = true
		f.Set("view", view)
	}
	if t := strings.TrimSpace(r.URL.Query().Get("q")); t != "" {
		q.Text = t
		f.Set("q", t)
	}
	q.After, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	q.Before, _ = strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	return q, f
}

// mark is one event on the feed's timeline: just enough to draw it.
type mark struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"` // milliseconds since 1970
	Group  string `json:"g"`
	Status string `json:"s"`
	Title  string `json:"t"`
}

// timeline answers the events of the last hours (hours=, at most 31
// days), with the feed's filters, newest first, for the timeline beside
// it: where things happened and where nothing did.
func (s *Server) timeline(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	q, _ := query(r, v)
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 || hours > 31*24 {
		hours = 24
	}
	q.Since = s.now().Add(-time.Duration(hours * float64(time.Hour)))
	q.Limit = events.MaxTimeline
	es, err := s.Events.List(r.Context(), q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	out := make([]mark, 0, len(es))
	for _, e := range es {
		out = append(out, mark{ID: e.ID, At: e.At.UnixMilli(), Group: group(e), Status: e.Status, Title: e.Title})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"now": s.now().UnixMilli(), "events": out})
}

// apiList answers the feed's filters (ns, view, q, after, before, limit) as JSON.
func (s *Server) apiList(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	q, _ := query(r, v)
	q.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	es, err := s.Events.List(r.Context(), q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if es == nil {
		es = []events.Event{}
	}
	writeJSON(w, es)
}

// apiEvent answers one event and its thread as JSON.
func (s *Server) apiEvent(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	e, ok, err := s.Events.Get(r.Context(), id, v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	thread, err := s.Events.Related(r.Context(), e, v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	if thread == nil {
		thread = []events.Event{}
	}
	writeJSON(w, map[string]any{"event": e, "thread": thread})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// group is the colour family of a kind.
func group(e events.Event) string {
	switch e.Kind {
	case events.KindPush, events.KindBranchCreated, events.KindBranchDeleted, events.KindRepoCreated, events.KindRepoDeleted:
		return "code"
	case events.KindPROpened, events.KindPRUpdated, events.KindPRMerged, events.KindPRClosed, events.KindPRReopened,
		events.KindApproved, events.KindRejected, events.KindApprovalCheck, events.KindFilesCheck:
		return "review"
	case events.KindPipeline, events.KindDeploy, events.KindUndeploy, events.KindRestore, events.KindAlert:
		return "deploy"
	}
	return "agent"
}

// shotFile serves a screenshot an agent showed in a chat, to whom may see it
// (events.Visibility.SeesShot); for anyone else, as for one not there, 404.
func (s *Server) shotFile(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	id, _, _ := strings.Cut(r.PathValue("file"), ".")
	if len(id) != 32 {
		http.NotFound(w, r)
		return
	}
	shot, found, err := s.Shots.Shot(r.Context(), id)
	if err != nil {
		http.Error(w, "it cannot be read right now", http.StatusServiceUnavailable)
		return
	}
	if !found || shot.File() != r.PathValue("file") || !v.SeesShot(shot) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	if shot.Film {
		w.Header().Set("Content-Type", "video/webm")
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// In parts too: a phone plays no video it cannot ask parts of.
	http.ServeContent(w, r, "", shot.At, bytes.NewReader(shot.PNG))
}
