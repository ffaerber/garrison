package agentapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
	"garrison/control-plane/internal/sandbox"
)

func TestGitFetchesOnlyWhatThePersonMayRead(t *testing.T) {
	env, _ := unitGit(t, "homepage", []string{"alice"}, []string{"bob"}, "todo")
	env.Person("root", true)
	env.Repo("garrison", "control-plane", map[string]string{"README.md": "x\n"})
	private := true
	env.Git.PutRepo(context.Background(), "garrison", "control-plane", gitserver.RepoIn{Private: &private})
	// What reaches the Git server's Git side, through a front that notes it.
	var mu sync.Mutex
	var reached []string
	target, _ := url.Parse(env.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ".git/") {
			mu.Lock()
			reached = append(reached, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
			mu.Unlock()
		}
		proxy.ServeHTTP(w, r)
	}))
	defer front.Close()
	g := &GitProxy{Gitea: &gateway.Gitea{Git: &gitserver.Client{URL: front.URL, ServiceKey: gittest.Key}, User: gittest.Platform}}
	inTurn := true
	h := g.Handler(func(w http.ResponseWriter, r *http.Request) (sandbox.Caller, bool) {
		if !inTurn || r.Header.Get("Authorization") != "Bearer sb" {
			w.WriteHeader(http.StatusUnauthorized)
			return sandbox.Caller{}, false
		}
		return sandbox.Caller{Agent: "homepage/dev", Person: "bob", Token: "kc"}, true
	})
	do := func(method, path string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(""))
		r.Header.Set("Authorization", "Bearer sb")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := do("GET", "/git/homepage/todo.git/info/refs?service=git-upload-pack"); code != 200 || !strings.Contains(body, "refs/heads/main") {
		t.Fatalf("clone: %d %q", code, body)
	}
	do("POST", "/git/homepage/todo.git/git-upload-pack")
	if strings.Join(reached, ",") != "GET /homepage/todo.git/info/refs?service=git-upload-pack,POST /homepage/todo.git/git-upload-pack?" {
		t.Errorf("reached the Git server: %v", reached)
	}
	reached = nil
	for _, c := range []struct{ method, path string }{
		{"GET", "/git/garrison/control-plane.git/info/refs?service=git-upload-pack"}, // bob may not read it
		{"GET", "/git/homepage/todo.git/info/refs?service=git-receive-pack"},         // a push
		{"POST", "/git/homepage/todo.git/git-receive-pack"},
		{"GET", "/git/homepage/todo.git/HEAD"},
		{"GET", "/git/../todo.git/info/refs?service=git-upload-pack"},
	} {
		if code, _ := do(c.method, c.path); code < 400 {
			t.Errorf("%s %s: %d", c.method, c.path, code)
		}
	}
	inTurn = false
	if code, _ := do("GET", "/git/homepage/todo.git/info/refs?service=git-upload-pack"); code != http.StatusUnauthorized {
		t.Errorf("between turns: %d", code)
	}
	if len(reached) != 0 {
		t.Errorf("reached the Git server: %v", reached)
	}
}
