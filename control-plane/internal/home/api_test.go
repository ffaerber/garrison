package home

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/storage"
)

func apiGet(h http.Handler, who, path string, header ...string) *httptest.ResponseRecorder {
	return apiDo(h, "GET", who, path, header...)
}

func apiDo(h http.Handler, method, who, path string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if who != "" {
		r.Header.Set(UserHeader, who)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The description lists every route served, and every route it lists is
// served, for a person signed in; the description itself needs no sign-in.
func TestTheAPIIsDescribed(t *testing.T) {
	was := streamFor
	streamFor = 20 * time.Millisecond
	defer func() { streamFor = was }()
	s := traceServer()
	s.Changes = newFakeChanges()
	s.Units, s.Autonomy = fakeUnitPages{"todo": "# todo\n"}, &fakeAutonomy{}
	s.People, s.Invites, s.Secrets = &fakePeople{passwords: map[string]string{}}, &events.MemoryInvites{}, &fakeSecrets{values: map[string]string{}}
	s.Providers, s.Snapshots = &fakeProviders{}, &fakeSnapshots{}
	s.Chats, s.ChatAgents = &events.MemoryChats{}, &fakeChatAgents{}
	s.Voice = &Voice{TTS: "http://tts.invalid", STT: "http://stt.invalid"}
	s.Storage = func(context.Context) (storage.Report, error) { return storage.Report{}, nil }
	h := s.APIHandler("https://app.garrison.home.test")
	w := apiGet(h, "", "/v1/openapi.json")
	var spec struct {
		OpenAPI string                               `json:"openapi"`
		Paths   map[string]map[string]map[string]any `json:"paths"`
		Servers []struct{ URL string }               `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil || w.Code != 200 || spec.OpenAPI != "3.0.3" || spec.Servers[0].URL != "https://api.garrison.home.test" {
		t.Fatalf("%d %v %s", w.Code, err, w.Body.String())
	}
	served := map[string]bool{}
	for _, rt := range s.apiRoutes() {
		if !rt.on(s) {
			if _, ok := spec.Paths[rt.Path]; ok {
				t.Errorf("%s is described but not served", rt.Path)
			}
			continue
		}
		served[rt.Path] = true
		if _, ok := spec.Paths[rt.Path][strings.ToLower(rt.Method)]; !ok {
			t.Errorf("%s %s is not described", rt.Method, rt.Path)
		}
		path := strings.NewReplacer("{id}", "1", "{ns}", "todo", "{repo}", "config", "{n}", "4", "{unit}", "todo", "{stack}", "todo", "{username}", "bob", "{name}", "x").Replace(rt.Path)
		if w := apiDo(h, rt.Method, "bob", path); rt.Method == "GET" && w.Code == http.StatusNotFound && !strings.Contains(path, "/1") {
			t.Errorf("%s: 404", path)
		}
		if w := apiDo(h, rt.Method, "", path); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a person: %d", rt.Method, path, w.Code)
		}
	}
	if len(spec.Paths) != len(served) {
		t.Errorf("%d paths described, %d served", len(spec.Paths), len(served))
	}
	if w := apiGet(h, "bob", "/v1/runs/1"); w.Code != 200 || !strings.Contains(w.Body.String(), "my private question") {
		t.Errorf("bob's own turn: %d %s", w.Code, w.Body.String())
	}
}

func TestWhoIsSignedIn(t *testing.T) {
	s, _ := server()
	w := apiGet(s.APIHandler(), "dave", "/v1/me")
	var m me
	json.Unmarshal(w.Body.Bytes(), &m)
	if w.Code != 200 || m.Person != "dave" || m.Root || strings.Join(m.Repos, ",") != "todo/app,todo/config" {
		t.Errorf("%d %+v", w.Code, m)
	}
	if w := apiGet(s.APIHandler(), "alice", "/v1/me"); !strings.Contains(w.Body.String(), `"root":true`) {
		t.Errorf("alice: %s", w.Body.String())
	}
}

// Only the front end may call the API from a browser, with the person's
// cookies; another site's page may not read the answers.
func TestOnlyTheFrontEndCallsFromABrowser(t *testing.T) {
	s, _ := server()
	h := s.APIHandler("https://app.garrison.home.test")
	w := apiGet(h, "dave", "/v1/me", "Origin", "https://app.garrison.home.test")
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.garrison.home.test" || w.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("the front end: %v", w.Header())
	}
	if w := apiGet(h, "dave", "/v1/me", "Origin", "https://evil.test"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another site: %v", w.Header())
	}
	r := httptest.NewRequest("OPTIONS", "/v1/events", nil)
	r.Header.Set("Origin", "https://app.garrison.home.test")
	pre := httptest.NewRecorder()
	h.ServeHTTP(pre, r)
	if pre.Code != http.StatusNoContent || !strings.Contains(pre.Header().Get("Access-Control-Allow-Headers"), "Last-Event-ID") {
		t.Errorf("preflight: %d %v", pre.Code, pre.Header())
	}
}

// The inbox lists what waits for the person; they approve and merge from
// the front end, as themselves, and no other site's page may make them.
func TestActingOnAChange(t *testing.T) {
	s, m := server()
	f := newFakeChanges()
	s.Changes, s.MergeWait = f, 50*time.Millisecond
	h := s.APIHandler("https://app.garrison.home.test")
	var in inboxJSON
	w := apiGet(h, "bob", "/v1/inbox")
	if err := json.Unmarshal(w.Body.Bytes(), &in); err != nil || len(in.Changes) != 1 || in.Changes[0].Number != 4 || in.Questions == nil || in.Broken == nil ||
		in.Changes[0].Files[0].What == "" {
		t.Fatalf("bob's inbox: %v %s", err, w.Body.String())
	}
	if w := apiDo(h, "POST", "bob", "/v1/changes/todo/config/4/approve", "Origin", "https://todo.todo.home.test"); w.Code != http.StatusForbidden || len(f.approved) != 0 {
		t.Errorf("from an app's page: %d %v", w.Code, f.approved)
	}
	w = apiDo(h, "POST", "alice", "/v1/changes/todo/config/4/approve", "Origin", "https://app.garrison.home.test")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error"`) || strings.Contains(w.Body.String(), "git: ") {
		t.Errorf("alice's own: %d %s", w.Code, w.Body.String())
	}
	var c changeJSON
	w = apiDo(h, "POST", "bob", "/v1/changes/todo/config/4/approve-and-merge", "Origin", "https://app.garrison.home.test")
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || w.Code != 200 || !c.Merged || !c.Approved || c.Approvals[0] != "bob" {
		t.Errorf("bob approves and merges: %d %s", w.Code, w.Body.String())
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Text: "in the app"})
	if len(es) != 2 || es[0].Title != "bob merged todo/config#4 in the app" {
		t.Errorf("the feed: %+v", es)
	}
	if w := apiGet(h, "dave", "/v1/changes/todo/config/4"); w.Code != http.StatusNotFound {
		t.Errorf("dave: %d", w.Code)
	}
}

// A change's diff, file by file, as the app shows it; not for someone who
// may not read its repo.
func TestAChangesDiff(t *testing.T) {
	s, _ := server()
	s.Changes = newFakeChanges()
	h := s.APIHandler("https://app.garrison.home.test")
	var d struct {
		Files []changes.DiffFile `json:"files"`
	}
	w := apiGet(h, "bob", "/v1/changes/todo/config/4/diff")
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || w.Code != 200 || len(d.Files) != 1 || d.Files[0].Path != "routines.yaml" ||
		d.Files[0].Added != 1 || d.Files[0].Hunks[0].Lines[1].Kind != "add" || d.Files[0].Hunks[0].Lines[1].New != 2 {
		t.Fatalf("bob: %d %s", w.Code, w.Body.String())
	}
	if w := apiGet(h, "dave", "/v1/changes/todo/config/4/diff"); w.Code != http.StatusNotFound {
		t.Errorf("dave: %d", w.Code)
	}
	if w := apiGet(h, "bob", "/v1/changes/todo/config/9/diff"); w.Code != http.StatusNotFound {
		t.Errorf("no such change: %d", w.Code)
	}
}
