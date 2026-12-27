package home

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/models"
)

// apiSend calls the API as who with a JSON body, from the front end.
func apiSend(h http.Handler, method, who, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(UserHeader, who)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://app.garrison.home.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// errorOf is the error an answer gives, "" if none.
func errorOf(w *httptest.ResponseRecorder) string {
	var e struct{ Error string }
	json.Unmarshal(w.Body.Bytes(), &e)
	return e.Error
}

// titled tells whether the feed holds an event with this title.
func titled(m *events.Memory, title string) bool {
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Limit: 100})
	for _, e := range es {
		if e.Title == title {
			return true
		}
	}
	return false
}

// A unit's page as JSON, its unit.md as HTML too, every text escaped; its
// admin switches who decides, back to people at once, to the agents as a
// change to approve.
func TestUnitsInTheAPI(t *testing.T) {
	s, m := server()
	s.Units = fakeUnitPages{"todo": "# todo: Our <b>todo</b> list\n\n- @coder: merge on app\n"}
	f := &fakeAutonomy{decide: agents.DecidePeople}
	s.Autonomy = f
	h := s.APIHandler("https://app.garrison.home.test")

	var u unitJSON
	w := apiGet(h, "alice", "/v1/units/todo")
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil || w.Code != 200 || u.Decide != "people" || !u.MayDecide ||
		!strings.Contains(u.HTML, "Our &lt;b&gt;todo&lt;/b&gt; list") || !strings.Contains(u.Markdown, "<b>todo</b>") {
		t.Fatalf("%d %v %+v", w.Code, err, u)
	}
	if w := apiGet(h, "bob", "/v1/units"); w.Code != 200 || !strings.Contains(w.Body.String(), `"html"`) {
		t.Errorf("bob's units: %d %s", w.Code, w.Body)
	}
	if w := apiGet(h, "bob", "/v1/units/shop"); w.Code != 404 {
		t.Errorf("a unit bob cannot see: %d", w.Code)
	}
	w = apiSend(h, "POST", "alice", "/v1/units/todo/decide", `{"decide":"agents"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"change":7`) || !titled(m, "alice proposed to turn the human in the loop off in todo in the app") {
		t.Errorf("to the agents: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/units/todo/decide", `{"decide":"maybe"}`); w.Code != 400 {
		t.Errorf("neither: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/units/todo/decide", `not json`); w.Code != 400 {
		t.Errorf("no JSON: %d", w.Code)
	}
}

// Snapshots and what agents did, through the API.
func TestAppsAndAgentsInTheAPI(t *testing.T) {
	s := appsServer()
	snaps := &fakeSnapshots{}
	s.Snapshots = snaps
	h := s.APIHandler("https://app.garrison.home.test")
	if w := apiGet(h, "erin", "/v1/apps"); !strings.Contains(w.Body.String(), `"unit":"lab","app":"secret","environment":"main","urls":["https://secret.home.test/"],"desired":1,"running":1,"state":"up","stack":"secret","snapshot":true`) {
		t.Errorf("erin's apps: %s", w.Body)
	}
	if w := apiSend(h, "POST", "erin", "/v1/apps/lab/secret/snapshot", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Took the snapshot manual-20261127-180000 of secret") {
		t.Errorf("erin snapshots lab's: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "erin", "/v1/apps/todo/todo/snapshot", ""); w.Code != 403 || len(snaps.taken) != 1 {
		t.Errorf("erin is not in todo: %d %v", w.Code, snaps.taken)
	}

	h = traceServer().APIHandler("https://app.garrison.home.test")
	var groups []agentGroup
	json.Unmarshal(apiGet(h, "dave", "/v1/agents").Body.Bytes(), &groups)
	if len(groups) != 1 || groups[0].Agent != "todo/designer" || len(groups[0].Runs) != 1 {
		t.Errorf("dave sees the designer's shared turn only: %+v", groups)
	}
	json.Unmarshal(apiGet(h, "alice", "/v1/agents?agent=garrison/operator").Body.Bytes(), &groups)
	if len(groups) != 1 || groups[0].Runs[0].Task != "look at the logs" {
		t.Errorf("one agent's: %+v", groups)
	}
}

// Links for people: a unit's admin invites into it, only root admins
// without a unit and for a new password; a link is answered once.
func TestPeopleInTheAPI(t *testing.T) {
	s, m := server()
	people := &fakePeople{list: []Person{{Username: "alice", Root: true, Enabled: true}, {Username: "dave", Enabled: true}}, passwords: map[string]string{}}
	s.People, s.Invites, s.Secrets = people, &events.MemoryInvites{}, &unitAdmins{}
	h := s.APIHandler("https://app.garrison.home.test")

	var l linkJSON
	w := apiSend(h, "POST", "dave", "/v1/invites", `{"unit":"todo","role":"member","note":"Erin"}`)
	if json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || !regexp.MustCompile(`^https://garrison\.home\.test/join\?token=[0-9a-f]{64}$`).MatchString(l.Link) ||
		l.For != "a new member of todo (Erin)" || !titled(m, "dave invited a new member of todo (Erin)") {
		t.Fatalf("dave invites into todo: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "dave", "/v1/invites", `{"note":"anyone"}`); w.Code != 403 || errorOf(w) != "Only root admins invite people without a unit." {
		t.Errorf("without a unit: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "dave", "/v1/invites", `{"unit":"todo","role":"owner"}`); w.Code != 400 {
		t.Errorf("a role that is none: %d", w.Code)
	}
	var p peopleJSON
	json.Unmarshal(apiGet(h, "dave", "/v1/people").Body.Bytes(), &p)
	if p.Root || len(p.People) != 0 || len(p.Invites) != 1 || p.Invites[0].Note != "Erin" || len(p.Units) != 1 {
		t.Errorf("dave's people: %+v", p)
	}
	if strings.Contains(apiGet(h, "dave", "/v1/people").Body.String(), "token") {
		t.Error("the list shows a token")
	}
	if w := apiSend(h, "POST", "dave", "/v1/people/alice/reset", ""); w.Code != 403 {
		t.Errorf("dave makes a reset link: %d", w.Code)
	}
	if w := apiSend(h, "POST", "alice", "/v1/people/dave/reset", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "a new password for dave") {
		t.Errorf("alice's reset link: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/people/nobody/reset", ""); w.Code != 400 {
		t.Errorf("for nobody: %d", w.Code)
	}
	id := p.Invites[0].ID
	if w := apiSend(h, "DELETE", "bob", "/v1/invites/1", ""); w.Code != 404 {
		t.Errorf("bob revokes dave's: %d", w.Code)
	}
	if w := apiSend(h, "DELETE", "dave", "/v1/invites/"+strconv.FormatInt(id, 10), ""); w.Code != 200 {
		t.Errorf("dave revokes his: %d %s", w.Code, w.Body)
	}
}

// Secrets by name: set, listed, never read back, deleted; logins and API
// keys; only by those who manage the unit's, and only from the front end.
func TestSecretsInTheAPI(t *testing.T) {
	s, m := server()
	f := &fakeSecrets{values: map[string]string{}}
	s.Secrets = f
	h := s.APIHandler("https://app.garrison.home.test")

	if w := apiSend(h, "PUT", "alice", "/v1/secrets/todo/db-password", `{"value":"hunter2"}`); w.Code != 200 || f.values["todo/db-password"] != "hunter2" ||
		!titled(m, "alice set the secret db-password of todo in the app") {
		t.Fatalf("set: %d %s %v", w.Code, w.Body, f.values)
	}
	w := apiGet(h, "alice", "/v1/secrets")
	if !strings.Contains(w.Body.String(), `{"units":["todo"],"ns":"todo","names":["db-password"]}`) || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("listed: %s", w.Body)
	}
	if w := apiSend(h, "PUT", "bob", "/v1/secrets/todo/db-password", `{"value":"mine"}`); w.Code != 403 || f.values["todo/db-password"] != "hunter2" {
		t.Errorf("bob: %d", w.Code)
	}
	r := httptest.NewRequest("PUT", "/v1/secrets/todo/db-password", strings.NewReader(`{"value":"evil"}`))
	r.Header.Set(UserHeader, "alice")
	r.Header.Set("Origin", "https://todo.todo.home.test")
	if w := httptest.NewRecorder(); func() int { h.ServeHTTP(w, r); return w.Code }() != 403 || f.values["todo/db-password"] != "hunter2" {
		t.Errorf("from an app's page: %d", w.Code)
	}
	if w := apiSend(h, "POST", "alice", "/v1/secrets/todo/logins", `{"login":"forum","site":"https://forum.example","username":"a","password":"b"}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"name":"login-forum"`) {
		t.Errorf("a login: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/secrets/todo/apikeys", `{"key":"Bad Name","site":"https://x.example","header":"Authorization","value":"k"}`); w.Code != 400 {
		t.Errorf("a key's bad name: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "DELETE", "alice", "/v1/secrets/todo/db-password", ""); w.Code != 200 || f.values["todo/db-password"] != "" {
		t.Errorf("deleted: %d %s", w.Code, w.Body)
	}
}

// The providers and models, for root admins only: never a key back.
func TestModelsInTheAPI(t *testing.T) {
	s, _ := server()
	keys := &rootKeys{values: map[string]string{"garrison/llm-ollama-cloud": "sk-ollama"}}
	prov := &fakeProviders{
		p: models.Providers{Default: "ollama-cloud/gpt-oss:120b", Providers: map[string]models.Provider{"ollama-cloud": {URL: "https://ollama.com/v1"}}},
		c: models.Catalog{"ollama-cloud/gpt-oss:120b": {Enabled: true}, "ollama-cloud/qwen": {}},
	}
	s.Secrets, s.Providers = keys, prov
	h := s.APIHandler("https://app.garrison.home.test")

	if w := apiGet(h, "dave", "/v1/models"); w.Code != 403 {
		t.Errorf("dave: %d", w.Code)
	}
	w := apiGet(h, "alice", "/v1/models")
	var mj modelsJSON
	if json.Unmarshal(w.Body.Bytes(), &mj); w.Code != 200 || mj.Default != "ollama-cloud/gpt-oss:120b" || len(mj.Providers) != 1 || !mj.Providers[0].Key ||
		mj.Providers[0].Enabled != 1 || mj.Providers[0].Total != 2 || strings.Contains(w.Body.String(), "sk-ollama") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "PUT", "alice", "/v1/models/providers/ollama-cloud/key", `{"key":"sk-new"}`); w.Code != 200 || keys.values["garrison/llm-ollama-cloud"] != "sk-new" ||
		!strings.Contains(w.Body.String(), `"done":"key"`) {
		t.Errorf("a new key: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "PUT", "dave", "/v1/models/providers/ollama-cloud/key", `{"key":"sk-dave"}`); w.Code != 403 || keys.values["garrison/llm-ollama-cloud"] != "sk-new" {
		t.Errorf("dave's key: %d", w.Code)
	}
	if w := apiSend(h, "POST", "alice", "/v1/models/providers", `{"name":"openrouter","url":"https://openrouter.ai/api/v1","key":"sk-or","include":["qwen/*"]}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"change":9`) || keys.values["garrison/llm-openrouter"] != "sk-or" {
		t.Errorf("a provider: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/models/choice", `{"default":"ollama-cloud/qwen","agents":{"coder":"ollama-cloud/gpt-oss:120b"}}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"change":11`) || prov.chosen[0] != "alice ollama-cloud/qwen coder=ollama-cloud/gpt-oss:120b" {
		t.Errorf("chosen: %d %s %v", w.Code, w.Body, prov.chosen)
	}
	if w := apiSend(h, "POST", "alice", "/v1/models/choice", `{"default":"nowhere/none"}`); w.Code != 400 {
		t.Errorf("a model not offered: %d %s", w.Code, w.Body)
	}
}

// With the front end set up, the dashboard's pages send people to the same
// page there; unit.md as Markdown, the forms' posts, the dashboard's JSON
// and someone's first visit stay here. The API tells a newcomer where to
// go first.
func TestPagesGoToTheApp(t *testing.T) {
	s, _ := server()
	s.Units = fakeUnitPages{"todo": "# todo\n"}
	s.App = "https://app.garrison.home.test"
	for from, to := range map[string]string{
		"/":                "https://app.garrison.home.test/",
		"/inbox":           "https://app.garrison.home.test/inbox",
		"/e/3":             "https://app.garrison.home.test/e/3",
		"/u":               "https://app.garrison.home.test/units",
		"/u/todo":          "https://app.garrison.home.test/u/todo",
		"/secrets?ns=todo": "https://app.garrison.home.test/secrets?ns=todo",
		"/c/todo/config/4": "https://app.garrison.home.test/c/todo/config/4",
		"/models":          "https://app.garrison.home.test/models",
	} {
		if w := get(s, "dave", from); w.Code != http.StatusFound || w.Header().Get("Location") != to {
			t.Errorf("%s: %d %s, want %s", from, w.Code, w.Header().Get("Location"), to)
		}
	}
	if w := get(s, "dave", "/u/todo.md"); w.Code != 200 || w.Body.String() != "# todo\n" {
		t.Errorf("unit.md: %d %s", w.Code, w.Body)
	}
	if w := get(s, "dave", "/api/events"); w.Code != 200 {
		t.Errorf("the dashboard's JSON: %d", w.Code)
	}
	if w := get(s, "newcomer", "/"); w.Code != 200 || !strings.Contains(w.Body.String(), "is being made") {
		t.Errorf("a first visit: %d %s", w.Code, w.Body)
	}
	w := apiGet(s.APIHandler(), "newcomer", "/v1/me")
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"first_visit":"https://garrison.home.test/"`) {
		t.Errorf("the API, for a newcomer: %d %s", w.Code, w.Body)
	}
}
