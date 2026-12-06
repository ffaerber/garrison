package home

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func apiGet(h http.Handler, who, path string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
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
	h := s.APIHandler("https://app.home.test")
	w := apiGet(h, "", "/v1/openapi.json")
	var spec struct {
		OpenAPI string                               `json:"openapi"`
		Paths   map[string]map[string]map[string]any `json:"paths"`
		Servers []struct{ URL string }               `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil || w.Code != 200 || spec.OpenAPI != "3.0.3" || spec.Servers[0].URL != "https://api.home.test" {
		t.Fatalf("%d %v %s", w.Code, err, w.Body.String())
	}
	served := 0
	for _, rt := range s.apiRoutes() {
		if !rt.on(s) {
			if _, ok := spec.Paths[rt.Path]; ok {
				t.Errorf("%s is described but not served", rt.Path)
			}
			continue
		}
		served++
		if _, ok := spec.Paths[rt.Path][strings.ToLower(rt.Method)]; !ok {
			t.Errorf("%s %s is not described", rt.Method, rt.Path)
		}
		path := strings.ReplaceAll(rt.Path, "{id}", "1")
		if w := apiGet(h, "bob", path); w.Code == http.StatusNotFound && !strings.Contains(path, "/1") {
			t.Errorf("%s: 404", path)
		}
		if w := apiGet(h, "", path); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without a person: %d", path, w.Code)
		}
	}
	if len(spec.Paths) != served {
		t.Errorf("%d paths described, %d served", len(spec.Paths), served)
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
	h := s.APIHandler("https://app.home.test")
	w := apiGet(h, "dave", "/v1/me", "Origin", "https://app.home.test")
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.home.test" || w.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("the front end: %v", w.Header())
	}
	if w := apiGet(h, "dave", "/v1/me", "Origin", "https://evil.test"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another site: %v", w.Header())
	}
	r := httptest.NewRequest("OPTIONS", "/v1/events", nil)
	r.Header.Set("Origin", "https://app.home.test")
	pre := httptest.NewRecorder()
	h.ServeHTTP(pre, r)
	if pre.Code != http.StatusNoContent || !strings.Contains(pre.Header().Get("Access-Control-Allow-Headers"), "Last-Event-ID") {
		t.Errorf("preflight: %d %v", pre.Code, pre.Header())
	}
}
