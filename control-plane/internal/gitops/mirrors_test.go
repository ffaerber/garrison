package gitops

import (
	"context"
	"encoding/json"
	"garrison/control-plane/internal/gitserver"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// A repo's mirrors in the Git server follow mirrors.yaml: set with the
// token from the unit's secret, and gone once the entry is.
func TestMirrorsFollowTheUnitsFile(t *testing.T) {
	var mu sync.Mutex
	have := []gitserver.Mirror{}
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/repos/todo/app" && r.Method == http.MethodGet:
			shown := []gitserver.Mirror{}
			for _, m := range have {
				m.Password = ""
				shown = append(shown, m)
			}
			json.NewEncoder(w).Encode(map[string]any{"name": "app", "mirrors": shown})
		case r.URL.Path == "/v1/repos/todo/app/mirrors" && r.Method == http.MethodPut:
			json.NewDecoder(r.Body).Decode(&have)
			puts++
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := t.TempDir()
	os.MkdirAll(filepath.Join(cfg, "secrets"), 0o755)
	os.WriteFile(filepath.Join(cfg, "secrets", "github-todo.yaml"), []byte("ENC[todo:ghp_e2e]"), 0o644)
	os.WriteFile(filepath.Join(cfg, "mirrors.yaml"), []byte("mirrors:\n  - repo: app\n    to: https://github.com/me/todo-app.git\n    token: github-todo\n"), 0o644)
	c := &Config{GitURL: srv.URL, User: "admin", password: "pw", HTTP: srv.Client(), Org: "garrison",
		Git: &gitserver.Client{URL: srv.URL, ServiceKey: "pw", HTTP: srv.Client()}}
	ctx := context.Background()
	for range 2 {
		if err := c.syncMirrors(ctx, unitKeys{}, map[string]string{"todo": cfg}); err != nil {
			t.Fatal(err)
		}
	}
	if puts != 1 || len(have) != 1 || have[0].Password != "ghp_e2e" || have[0].Username != "git" || have[0].URL != "https://github.com/me/todo-app.git" {
		t.Fatalf("%d puts, have %+v", puts, have)
	}
	os.Remove(filepath.Join(cfg, "mirrors.yaml"))
	if err := c.syncMirrors(ctx, unitKeys{}, map[string]string{"todo": cfg}); err != nil || len(have) != 0 {
		t.Errorf("taken out: %v, left %v", err, have)
	}
}
