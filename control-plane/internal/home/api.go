package home

// The API: what the dashboard shows, as JSON under /v1, and the live feed
// (/v1/stream), served by `garrison api` at api.<domain> for the front end
// at app.<domain> and for scripts and tests. Its description, OpenAPI 3,
// is made from the same table that routes it (/v1/openapi.json), so the two
// cannot drift; Swagger UI at api.<domain> reads it. Updates come as
// Server-Sent Events; everything sent is REST. Traefik's sign-in names the
// person, as for the dashboard: the sign-in's cookie holds for every name
// under the domain.

import (
	"net/http"
	"slices"
	"sort"
	"strings"

	"garrison/control-plane/internal/events"
)

// apiRoute is one route of the API, and how the description tells it.
type apiRoute struct {
	Method, Path string
	Tag, Summary string
	Params       []apiParam
	// Returns names the answer's schema: "Event", "[]Event", "stream" for
	// Server-Sent Events, or "" for any JSON.
	Returns string
	handler handler
	// on says whether the route is served: a part of the dashboard that is
	// not set up (no agent service, no deployer) has none.
	on func(s *Server) bool
}

type apiParam struct{ Name, In, Type, Desc string }

// feedParams are the feed's filters, which the list and the stream take.
var feedParams = []apiParam{
	{"ns", "query", "string", "only this unit's events"},
	{"view", "query", "string", "changes, deploys, agents, lessons or problems"},
	{"q", "query", "string", "only events with this text in their title, person, agent or repo"},
	{"after", "query", "integer", "only events after this ID"},
}

// changeParams name a change: its unit, repo and number.
var changeParams = []apiParam{
	{"ns", "path", "string", "the change's unit"},
	{"repo", "path", "string", "its repo"},
	{"n", "path", "integer", "its number"},
}

func (s *Server) apiRoutes() []apiRoute {
	always := func(*Server) bool { return true }
	hasChanges := func(s *Server) bool { return s.Changes != nil }
	return []apiRoute{
		{Method: "GET", Path: "/v1/me", Tag: "people", Summary: "Who is signed in, and what they see: root admin, their units and repos", Returns: "Me", handler: s.apiMe, on: always},
		{Method: "GET", Path: "/v1/events", Tag: "feed", Summary: "The feed's events the person may see, newest first", Returns: "[]Event",
			Params:  append(slices.Clone(feedParams), apiParam{"before", "query", "integer", "only events before this ID: the next page"}, apiParam{"limit", "query", "integer", "at most this many, up to 500; 100 by default"}),
			handler: s.apiList, on: always},
		{Method: "GET", Path: "/v1/events/{id}", Tag: "feed", Summary: "One event and its thread: its pull request's and commits' events, a routine's calls", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the event's ID"}}, handler: s.apiEvent, on: always},
		{Method: "GET", Path: "/v1/stream", Tag: "feed", Summary: "The live feed: each new event the person may see, as it is recorded, as Server-Sent Events (event: event, id: its ID, data: the event as JSON; event: reset when too many came at once). Starts after `after`, Last-Event-ID or now; ends after 15 minutes, and EventSource connects again",
			Returns: "stream", Params: feedParams, handler: s.stream, on: always},
		{Method: "GET", Path: "/v1/running", Tag: "agents", Summary: "The agents working now that the person may see", Returns: "",
			handler: s.apiRunning, on: func(s *Server) bool { return s.Running != nil }},
		{Method: "GET", Path: "/v1/runs/{id}", Tag: "agents", Summary: "One agent's turn step by step: thinking, what it said, each tool call with its result, its tokens and model", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the turn's ID"}}, handler: s.apiTrace, on: func(s *Server) bool { return s.Traces != nil }},
		{Method: "GET", Path: "/v1/inbox", Tag: "inbox", Summary: "Everything waiting for the person: questions agents asked them, changes theirs to approve or merge (or their own, waiting), and what is broken in their units", Returns: "Inbox",
			handler: s.apiInbox, on: always},
		{Method: "GET", Path: "/v1/changes/{ns}/{repo}/{n}", Tag: "changes", Summary: "One change (a pull request) as the person sees it: its files, approvals, checks, and whether it is theirs or approved by them", Returns: "Change",
			Params: changeParams, handler: s.apiChange, on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/approve", Tag: "changes", Summary: "Approve the change as the person; Gitea decides whether they may. Answers the change as it is then", Returns: "Change",
			Params: changeParams, handler: s.apiAct("approve"), on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/merge", Tag: "changes", Summary: "Merge the change as the person, once it has its approvals and checks", Returns: "Change",
			Params: changeParams, handler: s.apiAct("merge"), on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/approve-and-merge", Tag: "changes", Summary: "Approve the change and merge it once the checks the approval starts have passed (up to 40 seconds)", Returns: "Change",
			Params: changeParams, handler: s.apiAct("approve-and-merge"), on: hasChanges},
		{Method: "GET", Path: "/v1/apps", Tag: "apps", Summary: "The apps the person may see, their environments and whether they run", Returns: "",
			handler: s.apiApps, on: func(s *Server) bool { return s.Apps != nil }},
	}
}

// me is what /v1/me answers.
type me struct {
	Person string   `json:"person"`
	Root   bool     `json:"root"`  // a root admin: sees everything
	Units  []string `json:"units"` // they are a member of
	Repos  []string `json:"repos"` // unit/repo they may read
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	m := me{Person: v.Person, Root: v.All, Units: []string{}, Repos: []string{}}
	for u, ok := range v.Members {
		if ok {
			m.Units = append(m.Units, u)
		}
	}
	for rp, ok := range v.Repos {
		if ok {
			m.Repos = append(m.Repos, rp)
		}
	}
	sort.Strings(m.Units)
	sort.Strings(m.Repos)
	writeJSON(w, m)
}

// APIHandler serves the API. Origins are the front ends that may call it
// from a browser with the person's sign-in (CORS), e.g. https://app.<domain>.
func (s *Server) APIHandler(origins ...string) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.apiRoutes() {
		if rt.on(s) {
			mux.Handle(rt.Method+" "+rt.Path, s.signedIn(rt.handler))
		}
	}
	mux.HandleFunc("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.openAPI()) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	return cors(origins, mux)
}

// cors lets the browser call the API from origins only, with the person's
// cookies; a preflight is answered here, before the sign-in.
func cors(origins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A browser names the page that sends; a page of any other site
		// (an app under the same domain too) may not act for the person.
		// Scripts send no Origin.
		if o := r.Header.Get("Origin"); o != "" && r.Method != http.MethodGet && r.Method != http.MethodOptions && !slices.Contains(origins, o) {
			apiError(w, http.StatusForbidden, "only Garrison's own front end may act from a browser")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && slices.Contains(origins, o) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Last-Event-ID")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// openAPI describes the routes served, as OpenAPI 3.0.
func (s *Server) openAPI() map[string]any {
	ref := func(name string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + name} }
	paths := map[string]any{}
	for _, rt := range s.apiRoutes() {
		if !rt.on(s) {
			continue
		}
		var params []any
		for _, p := range rt.Params {
			params = append(params, map[string]any{"name": p.Name, "in": p.In, "required": p.In == "path", "description": p.Desc, "schema": map[string]any{"type": p.Type}})
		}
		var content map[string]any
		switch {
		case rt.Returns == "stream":
			content = map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}}
		case strings.HasPrefix(rt.Returns, "[]"):
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/" + rt.Returns[2:]}}}}
		case rt.Returns != "":
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/" + rt.Returns}}}
		default:
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object"}}}
		}
		op := map[string]any{"tags": []string{rt.Tag}, "summary": rt.Summary,
			"responses": map[string]any{
				"200": map[string]any{"description": "OK", "content": content},
				"401": map[string]any{"description": "not signed in"},
			}}
		if rt.Method == "POST" {
			op["responses"].(map[string]any)["409"] = map[string]any{"description": "refused, e.g. not theirs to approve or checks missing: error says why in plain words",
				"content": map[string]any{"application/json": map[string]any{"schema": ref("Error")}}}
		}
		if len(params) > 0 {
			op["parameters"] = params
		}
		item, _ := paths[rt.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[rt.Path] = item
		}
		item[strings.ToLower(rt.Method)] = op
	}
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	when := map[string]any{"type": "string", "format": "date-time"}
	boolean := map[string]any{"type": "boolean"}
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{"title": "Garrison", "version": "1",
			"description": "What Garrison's dashboard shows, for its front end, scripts and tests. Each person sees only what they may: the sign-in names them. Updates come live from /v1/stream (Server-Sent Events); everything sent is REST."},
		"servers": []any{map[string]any{"url": "https://api." + s.Domain}},
		"paths":   paths,
		"components": map[string]any{"schemas": map[string]any{
			"Event": map[string]any{"type": "object", "description": "One entry of the feed. Events never change: a new status is a new event.", "properties": map[string]any{
				"id": integer, "at": when, "updated": when, "source": str, "kind": str, "status": str, "unit": str, "repo": str, "audience": str,
				"actor": str, "agent": str, "started_by": str, "title": str, "detail": str, "link": str, "commit": str, "pr": integer, "key": str}},
			"Me": map[string]any{"type": "object", "properties": map[string]any{
				"person": str, "root": map[string]any{"type": "boolean"},
				"units": map[string]any{"type": "array", "items": str}, "repos": map[string]any{"type": "array", "items": str}}},
			"Inbox": map[string]any{"type": "object", "properties": map[string]any{
				"questions": map[string]any{"type": "array", "items": ref("Event")},
				"changes":   map[string]any{"type": "array", "items": ref("Change")},
				"broken":    map[string]any{"type": "array", "items": ref("Event")}}},
			"Change": map[string]any{"type": "object", "description": "A change: a pull request, as the person sees it", "properties": map[string]any{
				"unit": str, "repo": str, "number": integer, "title": str, "body": str, "author": str, "base": str, "url": str, "created": when,
				"files":     map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"path": str, "status": str, "what": str}}},
				"approvals": map[string]any{"type": "array", "items": str},
				"checks":    map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"name": str, "state": str, "detail": str}}},
				"merged":    boolean, "closed": boolean, "no_approval": boolean, "mine": boolean, "approved": boolean}},
			"Error": map[string]any{"type": "object", "properties": map[string]any{"error": str}},
		}},
	}
}
