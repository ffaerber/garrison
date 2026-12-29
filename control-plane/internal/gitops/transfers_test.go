package gitops

import (
	"context"
	"encoding/json"
	"garrison/control-plane/internal/gitserver"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

// A transfer moves the app's images, its repo and its stack and routines
// from one unit's config to the other's, and takes itself out; run again,
// it writes nothing twice.
func TestTransfer(t *testing.T) {
	t.Run("lab", func(t *testing.T) { testTransfer(t, "lab", "fd") })
	// A unit of its own, which has its name: there it is the unit's web.
	t.Run("fd", func(t *testing.T) { testTransfer(t, "fd", "web") })
}

// testTransfer moves research's fd to the unit unit, where it is called is.
func testTransfer(t *testing.T, unit, is string) {
	// As the template writes it: the unit's name in its image.
	stackFile := "source: fd\nentrypoint: web\nservices:\n  web: { image: \"{{registry}}/research/fd:{{commit}}\", port: 8080 }\n  cache: { image: \"redis:8\" }\nenvironments:\n  main: {}\n"
	config := map[string]map[string]string{ // unit -> path -> content, on main
		"research": {"stacks/fd.yaml": stackFile, "transfers/fd.yaml": "repo: fd\nstack: fd\nto: " + unit + "\nroutines: [fd-news]\n",
			"routines.yaml": "- name: daily\n  agent: sentry\n  every: 24h\n- name: fd-news\n  chain: news-page\n  repo: fd\n  every: 24h\n"},
		unit: {"routines.yaml": "- name: weekly\n  agent: coder\n  every: 168h\n"},
	}
	repos := map[string]bool{"research/fd": true}
	registry := map[string]string{} // repo:ref and repo@digest -> content
	registry["research/fd:abcdef123456"] = `{"schemaVersion":2,"config":{"digest":"sha256:c"},"layers":[{"digest":"sha256:l"}]}`
	registry["research/fd@sha256:c"], registry["research/fd@sha256:l"] = "config", "layer"
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		body, _ := io.ReadAll(r.Body)
		switch {
		case p == "/registry/token":
			io.WriteString(w, `{"token":"t"}`)
		case strings.HasPrefix(p, "/v2/") && strings.Contains(p, "/manifests/"):
			repo, ref, _ := strings.Cut(strings.TrimPrefix(p, "/v2/"), "/manifests/")
			switch r.Method {
			case http.MethodPut:
				registry[repo+":"+ref] = string(body)
				log = append(log, "manifest "+repo+":"+ref)
				w.WriteHeader(http.StatusCreated)
			default:
				m, ok := registry[repo+":"+ref]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
				io.WriteString(w, m)
			}
		case strings.HasPrefix(p, "/v2/") && strings.Contains(p, "/blobs/uploads/"):
			repo, _, _ := strings.Cut(strings.TrimPrefix(p, "/v2/"), "/blobs/")
			if r.Method == http.MethodPost {
				w.Header().Set("Location", "/v2/"+repo+"/blobs/uploads/u1")
				w.WriteHeader(http.StatusAccepted)
				return
			}
			registry[repo+"@"+r.URL.Query().Get("digest")] = string(body)
			log = append(log, "blob "+repo+"@"+r.URL.Query().Get("digest"))
			w.WriteHeader(http.StatusCreated)
		case strings.HasPrefix(p, "/v2/") && strings.Contains(p, "/blobs/"):
			repo, digest, _ := strings.Cut(strings.TrimPrefix(p, "/v2/"), "/blobs/")
			b, ok := registry[repo+"@"+digest]
			if !ok {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, b)
		case p == "/v1/units/"+unit:
			io.WriteString(w, "{}")
		case p == "/v1/repos/research/fd/move":
			delete(repos, "research/fd")
			repos[unit+"/"+is] = true
			log = append(log, "transfer "+string(body))
			if !strings.Contains(string(body), `"`+is+`"`) {
				t.Errorf("moved as %s", body)
			}
			io.WriteString(w, "{}")
		case strings.Contains(p, "/config/raw/"):
			unit, path, _ := strings.Cut(strings.TrimPrefix(p, "/v1/repos/"), "/config/raw/")
			c, ok := config[unit][path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, c)
		case strings.HasSuffix(p, "/config/commits") && r.Method == http.MethodPost:
			unit := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/repos/"), "/config/commits")
			var req gitserver.CommitIn
			json.Unmarshal(body, &req)
			var ops []string
			for _, f := range req.Files {
				if f.Delete {
					delete(config[unit], f.Path)
					ops = append(ops, "delete "+f.Path)
				} else {
					config[unit][f.Path] = string(f.Content)
					ops = append(ops, "write "+f.Path)
				}
			}
			log = append(log, "commit "+unit+": "+strings.Join(ops, ", ")+" ("+req.Message+")")
			io.WriteString(w, "{}")
		case strings.HasPrefix(p, "/v1/repos/") && strings.Count(p, "/") == 4:
			if !repos[strings.TrimPrefix(p, "/v1/repos/")] {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, "{}")
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "config")
	for path, c := range config["research"] {
		os.MkdirAll(filepath.Join(cfgDir, filepath.Dir(path)), 0o755)
		os.WriteFile(filepath.Join(cfgDir, path), []byte(c), 0o644)
	}
	var ran []string
	c := &Config{Domain: "example.com", GitURL: srv.URL, RegistryURL: srv.URL, User: "admin", password: "pw", HTTP: srv.Client(), WorkDir: dir,
		Git: &gitserver.Client{URL: srv.URL, ServiceKey: "pw", HTTP: srv.Client()},
		Run: func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return nil, nil
		}}
	deployed := map[string]App{"research/fd@main": {Unit: "research", Repo: "fd", Environment: "main", Stack: "fd.research", Commit: "abcdef1234567890"}}
	tr := mustTransfer(t, config["research"]["transfers/fd.yaml"])
	ctx := context.Background()
	if err := c.transfer(ctx, "research", cfgDir, "transfers/fd.yaml", tr, deployed); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(log, "\n"))
	}
	if registry[unit+"/"+is+":abcdef123456"] == "" || registry[unit+"/"+is+"@sha256:l"] != "layer" || registry[unit+"/"+is+"@sha256:c"] != "config" {
		t.Errorf("images: %v", registry)
	}
	if !repos[unit+"/"+is] {
		t.Error("the repo stayed")
	}
	if config[unit]["stacks/"+is+".yaml"] != strings.NewReplacer("{{registry}}/research/fd:", "{{registry}}/"+unit+"/"+is+":", "source: fd", "source: "+is).Replace(stackFile) || strings.Join(stackNames(config[unit]["routines.yaml"]), " ") != "weekly fd-news" || !strings.Contains(config[unit]["routines.yaml"], "repo: "+is+"\n") {
		t.Errorf("the new unit's config: %v", config[unit])
	}
	if _, ok := config["research"]["stacks/fd.yaml"]; ok || config["research"]["transfers/fd.yaml"] != "" || strings.Join(stackNames(config["research"]["routines.yaml"]), " ") != "daily" {
		t.Errorf("research's config: %v", config["research"])
	}
	if !slices.Contains(ran, "kubectl scale deployment --all --replicas 0 --namespace app-research-fd") {
		t.Errorf("not stopped: %v", ran)
	}
	// The new unit's config is written before the old one's.
	lab := slices.IndexFunc(log, func(l string) bool { return strings.HasPrefix(l, "commit "+unit+":") })
	research := slices.IndexFunc(log, func(l string) bool { return strings.HasPrefix(l, "commit research:") })
	if lab < 0 || research < lab || !strings.Contains(log[lab], "comes from research") {
		t.Errorf("commits:\n%s", strings.Join(log, "\n"))
	}
	// Resumed, as if the old config's commit had failed: nothing twice.
	log = nil
	if err := c.transfer(ctx, "research", cfgDir, "transfers/fd.yaml", tr, deployed); err == nil {
		t.Log("resumed")
	}
	for _, l := range log {
		if strings.HasPrefix(l, "transfer") || strings.HasPrefix(l, "manifest") || strings.HasPrefix(l, "commit "+unit) {
			t.Errorf("again: %s", l)
		}
	}
}

func stackNames(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if n, ok := strings.CutPrefix(l, "- name: "); ok {
			out = append(out, n)
		}
	}
	return out
}

func mustTransfer(t *testing.T, data string) *stack.Transfer {
	tr, err := stack.ParseTransfer([]byte(data), "research")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}
