package gitops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The push mirrors in Gitea follow mirrors.yaml: made with the token from
// the unit's secret, and gone once the entry is.
func TestMirrorsFollowTheUnitsFile(t *testing.T) {
	var mu sync.Mutex
	var have []map[string]any
	var made []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/v1/repos/todo/app/push_mirrors" && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(have)
		case r.URL.Path == "/api/v1/repos/todo/app/push_mirrors" && r.Method == http.MethodPost:
			var m map[string]any
			json.NewDecoder(r.Body).Decode(&m)
			made = append(made, m)
			have = append(have, map[string]any{"remote_name": "remote_mirror_1", "remote_address": m["remote_address"]})
			w.WriteHeader(http.StatusCreated)
		case strings.HasPrefix(r.URL.Path, "/api/v1/repos/todo/app/push_mirrors/") && r.Method == http.MethodDelete:
			have = nil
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
	c := &Config{GiteaURL: srv.URL, User: "admin", password: "pw", HTTP: srv.Client(), Org: "garrison"}
	ctx := context.Background()
	for range 2 {
		if err := c.syncMirrors(ctx, unitKeys{}, map[string]string{"todo": cfg}); err != nil {
			t.Fatal(err)
		}
	}
	if len(made) != 1 || made[0]["remote_password"] != "ghp_e2e" || made[0]["remote_username"] != "git" || made[0]["sync_on_commit"] != true || made[0]["interval"] != "8h0m0s" {
		t.Fatalf("made %v", made)
	}
	os.Remove(filepath.Join(cfg, "mirrors.yaml"))
	if err := c.syncMirrors(ctx, unitKeys{}, map[string]string{"todo": cfg}); err != nil || len(have) != 0 {
		t.Errorf("taken out: %v, left %v", err, have)
	}
}
