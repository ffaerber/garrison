package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"garrison/control-plane/internal/gitserver"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeGit serves the unit's repo list and plays git and kubectl.
type fakeGit struct {
	t      *testing.T
	repos  map[string]map[string]string // repo -> file -> content
	commit map[string]string            // repo -> HEAD
	failOn string                       // stack whose deploy fails
	calls  []string
	// notReady: the Kubernetes API does not answer yet, as right after a
	// restart.
	notReady bool
	// onSync, if set, is called as each sync asks whether it is.
	onSync func()
}

func newFake(t *testing.T) *fakeGit {
	return &fakeGit{t: t,
		repos: map[string]map[string]string{
			"traefik":       {"kubernetes.yaml": "kind: Deployment\nmetadata: {name: t}\n"},
			"control-plane": {"kubernetes.yaml": "kind: Deployment\nmetadata: {name: c}\n", "go.mod": "module x\n"},
			"grafana":       {"kubernetes.yaml": "kind: Deployment\nmetadata: {name: g}\n"},
			"platform":      {"README.md": "contracts\n"}, // no kubernetes.yaml: not a stack
		},
		commit: map[string]string{"traefik": "t1", "control-plane": "c1", "grafana": "g1", "platform": "p1"},
	}
}

func (f *fakeGit) api(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+gitserver.KeyFrom("secret") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/v1/units/garrison/repos" {
		http.NotFound(w, r)
		return
	}
	names := make([]string, 0, len(f.repos))
	for n := range f.repos {
		names = append(names, n)
	}
	slices.Sort(names)
	var list []map[string]any
	for _, n := range names {
		list = append(list, map[string]any{"name": n})
	}
	list = append(list, map[string]any{"name": "empty", "empty": true})
	list = append(list, map[string]any{"name": "Bad_Name"})
	json.NewEncoder(w).Encode(list)
}

func (f *fakeGit) run(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
	if name == "kubectl" && strings.Join(args, " ") == "get --raw /readyz" {
		if f.onSync != nil {
			f.onSync()
		}
		if f.notReady {
			return nil, errors.New("couldn't get current server API group list: connection refused")
		}
		return []byte("ok"), nil
	}
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch {
	case name == "git" && slices.Contains(args, "clone"):
		f.write(args[len(args)-1])
	case name == "git" && slices.Contains(args, "reset"):
		f.write(args[slices.Index(args, "-C")+1])
	case name == "git" && slices.Contains(args, "rev-parse"):
		return []byte(f.commit[filepath.Base(args[slices.Index(args, "-C")+1])] + "\n"), nil
	case name == "kubectl" && args[0] == "apply":
		if stackOf(args) == f.failOn {
			return nil, errors.New("deploy failed")
		}
	}
	return nil, nil
}

func (f *fakeGit) write(dir string) {
	os.RemoveAll(dir)
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	for file, content := range f.repos[filepath.Base(dir)] {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

// stackOf is the stack a kubectl command selects.
func stackOf(args []string) string {
	for i, a := range args {
		if a == "--selector" && i+1 < len(args) {
			return strings.TrimPrefix(args[i+1], "garrison.io/stack=")
		}
	}
	return ""
}

func (f *fakeGit) deploys() []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "kubectl apply") {
			out = append(out, stackOf(strings.Fields(c)))
		}
	}
	return out
}

func (f *fakeGit) removed(name string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, "kubectl delete") && stackOf(strings.Fields(c)) == name {
			return true
		}
	}
	return false
}

func setup(t *testing.T) (*Config, *fakeGit) {
	f := newFake(t)
	srv := httptest.NewServer(http.HandlerFunc(f.api))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("secret\n"), 0o600)
	c := &Config{Domain: "example.com", GitURL: srv.URL, User: "admin", PasswordFile: pw,
		Org: "garrison", WorkDir: filepath.Join(dir, "work"), Run: f.run}
	return c, f
}

func TestOnceDeploysEveryStackControlPlaneLast(t *testing.T) {
	c, f := setup(t)
	s, err := c.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana traefik control-plane" {
		t.Errorf("deploy order = %q", got)
	}
	if got := strings.Join(s.Names(), " "); got != "control-plane grafana traefik" {
		t.Errorf("applied = %q", got)
	}
	for _, call := range f.calls {
		if strings.Contains(call, "secret") {
			t.Errorf("password on a command line: %s", call)
		}
	}
}

func TestOnlyMovedReposAreDeployed(t *testing.T) {
	c, f := setup(t)
	ctx := context.Background()
	c.Once(ctx)
	f.calls = nil
	if _, err := c.Sync(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(f.deploys()) != 0 {
		t.Errorf("unchanged repos deployed: %v", f.deploys())
	}
	f.commit["grafana"] = "g2"
	if _, err := c.Sync(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana" {
		t.Errorf("deployed %q, want only grafana", got)
	}
}

func TestStackIsRemovedWithItsRepo(t *testing.T) {
	c, f := setup(t)
	ctx := context.Background()
	c.Once(ctx)
	delete(f.repos, "grafana")
	s, err := c.Sync(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !f.removed("grafana") {
		t.Error("grafana was not taken down")
	}
	if _, ok := s.Stacks["grafana"]; ok {
		t.Error("grafana still recorded")
	}
	// A repo that drops its kubernetes.yaml stops being a stack too.
	delete(f.repos["traefik"], "kubernetes.yaml")
	f.commit["traefik"] = "t2"
	c.Sync(ctx, false)
	if !f.removed("traefik") {
		t.Error("traefik was not taken down after losing kubernetes.yaml")
	}
	if f.removed("platform") {
		t.Error("a repo that never was a stack was removed")
	}
}

func TestFailedDeployIsRetriedAndHoldsBackTheControlPlane(t *testing.T) {
	c, f := setup(t)
	ctx := context.Background()
	f.failOn = "grafana"
	if _, err := c.Once(ctx); err == nil {
		t.Fatal("failed deploy reported success")
	}
	if slices.Contains(f.deploys(), "control-plane") {
		t.Error("control-plane was replaced although another deploy failed")
	}
	if s, _ := ReadState(c.WorkDir); s.Stacks["traefik"] != "t1" || s.Stacks["grafana"] != "" {
		t.Errorf("state after partial failure = %v", s.Stacks)
	}
	f.failOn = ""
	f.calls = nil
	if _, err := c.Sync(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana control-plane" {
		t.Errorf("retry deployed %q, want grafana then control-plane", got)
	}
}

func TestNetrcNamesTheGitHost(t *testing.T) {
	c, _ := setup(t)
	c.GitURL = "http://git:3000"
	c.prepare()
	netrc, _ := os.ReadFile(filepath.Join(c.WorkDir, "home", "git", ".netrc"))
	if want := "machine git login admin password " + gitserver.KeyFrom("secret") + "\n"; string(netrc) != want {
		t.Errorf(".netrc = %q, want %q", netrc, want)
	}
}

// Right after a restart the Kubernetes API answers later than the
// deployer: a sync then applies nothing and fails nothing, and the next one
// deploys everything.
func TestNothingIsAppliedBeforeTheAPIIsReady(t *testing.T) {
	c, f := setup(t)
	f.notReady = true
	if _, err := c.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "not ready yet") {
		t.Fatalf("sync before the API: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("it did something: %v", f.calls)
	}
	f.notReady = false
	if _, err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana traefik control-plane" {
		t.Errorf("deploys once ready: %q", got)
	}
}

// The deployer deploys everything once as it starts, whatever the state
// says: once, also when a stack fails. Only that stack is tried again by
// the syncs after, with the control plane, held back, after it.
func TestServeDeploysEverythingOnceAlsoWhenAStackFails(t *testing.T) {
	c, f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := c.Once(ctx); err != nil {
		t.Fatal(err)
	}
	// It starts again; grafana fails for three syncs, and the fifth ends it.
	f.failOn, f.calls = "grafana", nil
	syncs := 0
	f.onSync = func() {
		switch syncs++; syncs {
		case 4:
			f.failOn = ""
		case 6:
			cancel()
		}
	}
	if err := c.Serve(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana traefik grafana grafana grafana control-plane" {
		t.Errorf("deployed %q: everything once, then only what had failed", got)
	}
}

// A sync that ends before it can deploy anything has forced nothing: the
// next one is forced again.
func TestAForcedSyncThatCouldNotStartIsForcedAgain(t *testing.T) {
	c, f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := c.Once(ctx); err != nil {
		t.Fatal(err)
	}
	f.notReady, f.calls = true, nil
	syncs := 0
	f.onSync = func() {
		switch syncs++; syncs {
		case 2:
			f.notReady = false
		case 4:
			cancel()
		}
	}
	if err := c.Serve(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.deploys(), " "); got != "grafana traefik control-plane" {
		t.Errorf("deployed %q, want everything once, when the API was ready", got)
	}
}
