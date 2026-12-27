package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/secrets"
	"garrison/control-plane/internal/stack"
)

const todoStack = `source: todo
entrypoint: web
services:
  web: { image: "{{registry}}/homepage/todo:{{commit}}", port: 8080 }
  db: { image: postgres:19-alpine, env: { POSTGRES_PASSWORD_FILE: /run/secrets/db } }
environments:
  main: { private: true }
  dev: { private: true }
`

// fakeApps plays the Git server (API and git), the registry and the cluster for app units.
type fakeApps struct {
	mu       sync.Mutex
	t        *testing.T
	repos    map[string][]string          // org -> repos
	files    map[string]map[string]string // org/repo@branch -> file -> content
	commits  map[string]string            // org/repo@branch -> commit
	packages map[string]bool              // owner/name/tag
	pulls    map[string]string            // org/repo -> its open pull requests, as JSON
	props    map[string]string            // ZFS dataset -> garrison:restored
	zfsAway  bool                         // zfs get fails, as while the cluster starts
	composes map[string]string            // Swarm stack -> the compose file it was last deployed with
	calls    []string
	missing  map[string]bool // unit/repo the Git server does not have (yet)
	// failDeploy is the stack whose deploy fails.
	failDeploy string
	// failJobs are the Jobs that fail, by name (job-<name>); the others
	// succeed. jobs are the Jobs made, in order.
	failJobs map[string]bool
	jobs     []string
	// fileCommits are the commits that last changed config files, by path,
	// and restoreLog the commits of restores/, newest first; config's head
	// for both when unset.
	fileCommits map[string]string
	restoreLog  []string
}

func (f *fakeApps) api(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	parts := strings.Split(p, "/")
	switch {
	case p == "/registry/token":
		w.Write([]byte(`{"token":"t"}`))
	case strings.HasPrefix(p, "/v2/") && strings.Contains(p, "/manifests/"):
		// HEAD /v2/<unit>/<name>/manifests/<tag>
		if !f.packages[parts[2]+"/"+parts[3]+"/"+parts[5]] {
			http.NotFound(w, r)
		}
	case p == "/v1/units":
		out := []map[string]string{{"name": "garrison"}}
		for org := range f.repos {
			out = append(out, map[string]string{"name": org})
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(p, "/v1/units/") && strings.HasSuffix(p, "/repos"):
		out := []map[string]any{}
		for _, name := range f.repos[parts[3]] {
			out = append(out, map[string]any{"name": name})
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(p, "/v1/repos/") && !slices.Contains(f.repos[parts[3]], parts[4]):
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
	case strings.HasPrefix(p, "/v1/repos/") && strings.HasSuffix(p, "/changes"):
		if js, ok := f.pulls[parts[3]+"/"+parts[4]]; ok {
			w.Write([]byte(js))
			return
		}
		w.Write([]byte("[]"))
	case strings.HasPrefix(p, "/v1/repos/") && strings.HasSuffix(p, "/branches"):
		out := []map[string]any{}
		for k, sha := range f.commits {
			if repo, branch, _ := strings.Cut(k, "@"); repo == parts[3]+"/"+parts[4] {
				out = append(out, map[string]any{"name": branch, "sha": sha})
			}
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(p, "/v1/repos/") && len(parts) == 5:
		w.Write([]byte(`{"name":"x"}`))
	default:
		http.NotFound(w, r)
	}
}

// branchOf maps a checkout dir .../apps/<org>/<repo>/@<branch> to org/repo@branch.
func branchOf(dir string) string {
	branch := strings.TrimPrefix(filepath.Base(dir), "@")
	repo := filepath.Base(filepath.Dir(dir))
	org := filepath.Base(filepath.Dir(filepath.Dir(dir)))
	return org + "/" + repo + "@" + branch
}

func (f *fakeApps) run(_ context.Context, _ []string, stdin []byte, name string, args ...string) ([]byte, error) {
	if name == "kubectl" && strings.Join(args, " ") == "get --raw /readyz" {
		return []byte("ok"), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if st := deployOf(call); st != "" && st == f.failDeploy {
		return nil, errors.New("the deploy failed")
	}
	if deployOf(call) != "" {
		if f.composes == nil {
			f.composes = map[string]string{}
		}
		f.composes[deployOf(call)] = string(stdin)
	}
	dirArg := func() string {
		if i := slices.Index(args, "-C"); i >= 0 {
			return args[i+1]
		}
		return args[len(args)-1]
	}
	switch {
	case strings.HasPrefix(call, "kubectl get secret registry-pull"):
		return []byte(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":"registry-pull"},"data":{".dockerconfigjson":"e30="}}`), nil
	case strings.HasPrefix(call, "kubectl delete job "):
		f.jobs = append(f.jobs, args[2])
	case strings.HasPrefix(call, "kubectl get job "):
		if f.failJobs[args[2]] {
			return []byte("|Failed=True:BackoffLimitExceeded;"), nil
		}
		return []byte("1|Complete=True:;"), nil
	case strings.HasPrefix(call, "kubectl get deployments,pods "):
		return []byte(appPods(1, upSince(time.Now().Add(-time.Minute)))), nil // every app runs
	case strings.HasPrefix(call, "kubectl logs job/"):
		return []byte("the log of " + args[1]), nil
	case name == "git" && (slices.Contains(args, "clone") || slices.Contains(args, "reset")):
		dir := dirArg()
		if repo, _, _ := strings.Cut(branchOf(dir), "@"); f.missing[repo] {
			return nil, errors.New("exit status 128: remote: Repository not found")
		}
		os.RemoveAll(dir)
		os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
		for file, content := range f.files[branchOf(dir)] {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755)
			os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644)
		}
	case name == "git" && slices.Contains(args, "rev-parse"):
		return []byte(f.commits[branchOf(dirArg())] + "\n"), nil
	case name == "git" && slices.Contains(args, "log"):
		if !slices.Contains(args, "-1") && f.restoreLog != nil {
			return []byte(strings.Join(f.restoreLog, "\n") + "\n"), nil
		}
		if c, ok := f.fileCommits[args[len(args)-1]]; ok {
			return []byte(c + "\n"), nil
		}
		// The commit that last changed a file: config's head will do.
		return []byte(f.commits[branchOf(dirArg())] + "\n"), nil

	case name == "zfs" && args[0] == "get":
		if f.zfsAway {
			return nil, errors.New("the zfs pod does not answer")
		}
		if v, ok := f.props[args[len(args)-1]]; ok {
			return []byte(v + "\n"), nil
		}
		return []byte("-\n"), nil
	case name == "zfs" && args[0] == "set":
		_, v, _ := strings.Cut(args[1], "=")
		f.props[args[len(args)-1]] = v
	}
	return nil, nil
}

// deployOf is the stack a call applies, as apply.Stack does: kubectl apply
// into the environment's namespace, pruning by the stack's label; or "".
func deployOf(call string) string {
	if !strings.HasPrefix(call, "kubectl apply --namespace app-") || !strings.Contains(call, " --prune ") {
		return ""
	}
	_, after, _ := strings.Cut(call, "--selector garrison.io/stack=")
	stack, _, _ := strings.Cut(after, " ")
	return stack
}

// removal is the call that takes the stack down: its namespace goes.
func removal(stack string) string {
	return "kubectl delete deployments,services,ingresses,networkpolicies,middlewares.traefik.io,virtualmachines.kubevirt.io --namespace " + render.NamespaceOf(stack) + " --all --ignore-not-found --wait=false"
}

func (f *fakeApps) deployed() []string {
	var out []string
	for _, c := range f.calls {
		if st := deployOf(c); st != "" {
			out = append(out, st)
		}
	}
	return out
}

func setupApps(t *testing.T) (*Config, *fakeApps) {
	f := &fakeApps{t: t,
		repos: map[string][]string{"homepage": {"config", "todo", "notes"}},
		files: map[string]map[string]string{
			"homepage/config@main": {"members.yaml": "admins: [alice]\n", "stacks/todo.yaml": todoStack},
		},
		commits: map[string]string{
			"homepage/config@main": "c0c0c0c0c0c01111",
			"homepage/todo@main":   "aaaaaaaaaaaa1111",
			"homepage/todo@dev":    "bbbbbbbbbbbb2222",
			"homepage/notes@main":  "cccccccccccc3333",
		},
		packages: map[string]bool{"homepage/todo/aaaaaaaaaaaa": true},
		props:    map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.api))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "repos", "platform"), 0o755)
	os.WriteFile(filepath.Join(dir, "repos", "platform", "reserved-hostnames.yaml"), []byte("reserved: [grafana]\n"), 0o644)
	c := &Config{Domain: "example.com", GitURL: srv.URL, RegistryURL: srv.URL, User: "admin", Org: "garrison", WorkDir: dir,
		Run: f.run, HTTP: srv.Client(), password: "pw", waiting: map[string]string{},
		Git: &gitserver.Client{URL: srv.URL, ServiceKey: "pw", HTTP: srv.Client()}}
	return c, f
}

// TestAFrontEndOfItsOwnRepoDeploysWithItsBackEnd: a stack whose front end
// is built in a repo of its own ({{commit:<repo>}}) runs that repo's
// commit on the same branch, else on main's, waits for its image, and
// redeploys when it moves.
func TestAFrontEndOfItsOwnRepoDeploysWithItsBackEnd(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	f.repos["homepage"] = append(f.repos["homepage"], "todo-web")
	f.files["homepage/config@main"]["stacks/todo.yaml"] = `source: todo
entrypoint: web
services:
  web: { image: "{{registry}}/homepage/todo-web:{{commit:todo-web}}", port: 8080 }
  api: { image: "{{registry}}/homepage/todo:{{commit}}", port: 8081, path: /api }
environments:
  main: { private: true }
  dev: { private: true }
`
	f.commits["homepage/todo-web@main"] = "eeeeeeeeeeee1111"
	f.packages["homepage/todo/bbbbbbbbbbbb"] = true

	// The front end's image is not built yet: nothing is deployed.
	apps, _ := c.syncApps(ctx, false, map[string]App{})
	if len(f.deployed()) != 0 {
		t.Fatalf("deployed %v without the front end's image", f.deployed())
	}
	// Built: main and dev run it at main's commit, dev having no branch there.
	f.packages["homepage/todo-web/eeeeeeeeeeee"] = true
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage dev-todo.homepage" && got != "dev-todo.homepage todo.homepage" {
		t.Fatalf("deployed %q, want main and dev", got)
	}
	for _, st := range []string{"todo.homepage", "dev-todo.homepage"} {
		if !strings.Contains(f.composes[st], "git.garrison.example.com/homepage/todo-web:eeeeeeeeeeee") {
			t.Errorf("%s runs another front end:\n%s", st, f.composes[st])
		}
	}
	if a := apps["homepage/todo@dev"]; a.Commits["todo-web"] != "eeeeeeeeeeee1111" || a.Commit != "bbbbbbbbbbbb2222" {
		t.Errorf("dev = %+v", a)
	}
	// The front end gets a branch dev: dev moves to it, main stays.
	f.commits["homepage/todo-web@dev"] = "ffffffffffff2222"
	f.packages["homepage/todo-web/ffffffffffff"] = true
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := strings.Join(f.deployed(), " "); got != "dev-todo.homepage" {
		t.Errorf("deployed %q, want only dev-todo", got)
	}
	if !strings.Contains(f.composes["dev-todo.homepage"], "todo-web:ffffffffffff") {
		t.Errorf("dev runs another front end:\n%s", f.composes["dev-todo.homepage"])
	}
	// Nothing moved: nothing is redeployed.
	f.calls = nil
	c.syncApps(ctx, false, apps)
	if len(f.deployed()) != 0 {
		t.Errorf("redeployed %v with nothing changed", f.deployed())
	}
}

func TestAppsDeployOnceTheirImageExists(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	// main's image exists; dev's commit has none yet; notes has no stack.yaml.
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage" {
		t.Errorf("deployed %q, want todo", got)
	}
	if a := apps["homepage/todo@main"]; a.Stack != "todo.homepage" || a.Commit != "aaaaaaaaaaaa1111" {
		t.Errorf("apps = %+v", apps)
	}
	// The state says where the sign-in stands in front, for the gateway's browser.
	if a := apps["homepage/todo@main"]; !a.Private || !slices.Equal(a.Hosts, []string{"todo.homepage"}) {
		t.Errorf("private %v, hosts %v", a.Private, a.Hosts)
	}
	if _, ok := apps["homepage/todo@dev"]; ok {
		t.Error("dev deployed without its image")
	}
	// Its namespace gets the platform's pull secret, for the image.
	if !slices.Contains(f.calls, "kubectl get secret registry-pull --namespace garrison --output json") {
		t.Errorf("deploy without the pull secret: %v", f.calls)
	}

	// The pipeline pushes dev's image: dev is deployed as dev-todo; main is not redeployed.
	f.packages["homepage/todo/bbbbbbbbbbbb"] = true
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := strings.Join(f.deployed(), " "); got != "dev-todo.homepage" {
		t.Errorf("deployed %q, want only dev-todo", got)
	}

	// A new commit on main without an image: main stays where it was.
	f.commits["homepage/todo@main"] = "dddddddddddd4444"
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if len(f.deployed()) != 0 || apps["homepage/todo@main"].Commit != "aaaaaaaaaaaa1111" {
		t.Errorf("main moved without an image: %v %+v", f.deployed(), apps["homepage/todo@main"])
	}

	// The branch dev is deleted: dev-todo is taken down, main stays.
	delete(f.commits, "homepage/todo@dev")
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if !slices.Contains(f.calls, removal("dev-todo.homepage")) || slices.Contains(f.calls, removal("todo.homepage")) {
		t.Errorf("calls = %v", f.calls)
	}
	if _, ok := apps["homepage/todo@dev"]; ok {
		t.Error("dev still recorded")
	}

	// A change to its stack file redeploys it (main back at its built commit).
	f.commits["homepage/todo@main"] = "aaaaaaaaaaaa1111"
	f.files["homepage/config@main"]["stacks/todo.yaml"] = strings.Replace(todoStack, "port: 8080 }", "port: 8080, resources: { memory: 128Mi } }", 1)
	f.commits["homepage/config@main"] = "c0c0c0c0c0c02222"
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage" {
		t.Errorf("deployed %q after its stack changed, want todo", got)
	}
	// Another change of config, not to it, does not.
	f.files["homepage/config@main"]["members.yaml"] = "admins: [alice, carol]\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c03333"
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if len(f.deployed()) != 0 {
		t.Errorf("redeployed %v for members.yaml", f.deployed())
	}

	// The stack file is removed: todo is taken down and its hostnames are free again.
	delete(f.files["homepage/config@main"], "stacks/todo.yaml")
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if !slices.Contains(f.calls, removal("todo.homepage")) || len(apps) != 0 {
		t.Errorf("calls = %v, apps = %v", f.calls, apps)
	}
	data, _ := os.ReadFile(c.claimsFile())
	if strings.Contains(string(data), `"todo.homepage"`) {
		t.Errorf("claims still hold todo: %s", data)
	}
}

func TestAppsThatBreakTheRulesAreNotDeployed(t *testing.T) {
	for name, c := range map[string]struct{ file, stack string }{
		"stack named unlike its file": {"todo", "stack: other\n" + todoStack},
		"stack of another unit":       {"todo", "unit: garrison\n" + todoStack},
		"not a valid stack":           {"todo", "source: todo\n"},
		"source that does not exist":  {"todo", strings.Replace(todoStack, "source: todo", "source: nothing", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, f := setupApps(t)
			f.files["homepage/config@main"] = map[string]string{"stacks/" + c.file + ".yaml": c.stack}
			apps, errs := cfg.syncApps(context.Background(), false, map[string]App{})
			if len(errs) == 0 {
				t.Error("no error reported")
			}
			if len(f.deployed()) != 0 || len(apps) != 0 {
				t.Errorf("deployed %v, apps %v", f.deployed(), apps)
			}
		})
	}
}

func TestAStackWithoutSourceIsDeployedAsConfigSays(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	f.files["homepage/config@main"]["stacks/whoami.yaml"] = "entrypoint: web\nservices:\n  web: { image: traefik/whoami:v1.11, port: 80 }\nenvironments:\n  main: { private: true }\n"
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if a := apps["homepage/whoami@main"]; a.Stack != "whoami.homepage" || a.Commit != "c0c0c0c0c0c01111" || a.Source != "" {
		t.Fatalf("apps = %+v", apps)
	}
	// Config moves on without touching it: it stays.
	f.commits["homepage/config@main"] = "c0c0c0c0c0c02222"
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if slices.Contains(f.deployed(), "whoami.homepage") {
		t.Errorf("redeployed: %v", f.deployed())
	}
}

func TestAHostnameIsFirstComeFirstServed(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	f.files["homepage/config@main"]["stacks/todo.yaml"] = strings.Replace(todoStack, "  db: { image: postgres:19-alpine, env: { POSTGRES_PASSWORD_FILE: /run/secrets/db } }", "  db: { image: postgres:19-alpine, env: { POSTGRES_PASSWORD_FILE: /run/secrets/db } }\n  api: { image: x/api:1, port: 81, public: api }", 1)
	apps, _ := c.syncApps(ctx, false, map[string]App{})
	// Another stack of the unit named like todo's public service would
	// take its hostname; another unit's todo would not: its unit is in
	// its address.
	f.files["homepage/config@main"]["stacks/todo-api.yaml"] = "entrypoint: web\nservices:\n  web: { image: x/y:1, port: 80 }\nenvironments:\n  main: {}\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c09999"
	f.calls = nil
	apps, errs := c.syncApps(ctx, false, apps)
	if len(errs) == 0 || len(f.deployed()) != 0 {
		t.Errorf("the clash was not refused: errs %v, deployed %v", errs, f.deployed())
	}
	if _, ok := apps["homepage/todo@main"]; !ok {
		t.Error("the first app lost its deployment")
	}
}

func TestChangesGetPreviews(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	f.files["homepage/config@main"]["stacks/todo.yaml"] = todoStack + "  preview: { private: true }\n"
	f.packages["homepage/todo/eeeeeeeeeeee"] = true
	f.pulls = map[string]string{"homepage/todo": `[{"number":7,"head":"agent/dev/bob-1","head_sha":"eeeeeeeeeeee5555"}]`}
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if a, ok := apps["homepage/todo@pr-7"]; !ok || a.Stack != "pr-7-todo.homepage" || a.Commit != "eeeeeeeeeeee5555" {
		t.Fatalf("apps = %+v", apps)
	}
	if _, ok := apps["homepage/todo@preview"]; ok {
		t.Error("the preview environment itself was deployed")
	}
	// The change is merged or closed: its preview goes.
	f.pulls = nil
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if _, ok := apps["homepage/todo@pr-7"]; ok {
		t.Error("the preview stayed")
	}
	removed := false
	for _, call := range f.calls {
		removed = removed || call == removal("pr-7-todo.homepage")
	}
	if !removed {
		t.Errorf("not taken down: %v", f.calls)
	}
}

func (f *fakeApps) called(prefix string) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func TestRedeploysSnapshotFirstAndRestoresRunOnce(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	// The first deploy has no data to keep.
	if got := f.called("zfs snapshot"); len(got) != 0 {
		t.Errorf("snapshot before the first deploy: %v", got)
	}

	// A new commit: its data is snapshotted before the redeploy.
	f.commits["homepage/todo@main"] = "eeeeeeeeeeee5555"
	f.packages["homepage/todo/eeeeeeeeeeee"] = true
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	snap := f.called("zfs snapshot -r garrison/ns/homepage/stacks/todo@deploy-")
	deploy := slices.IndexFunc(f.calls, func(s string) bool { return deployOf(s) != "" })
	if len(snap) != 1 || !strings.HasSuffix(snap[0], "-eeeeeee") || deploy < slices.Index(f.calls, snap[0]) {
		t.Errorf("calls = %v", f.calls)
	}

	// A restore request in config: carried out, then todo deployed again at its commit.
	f.files["homepage/config@main"]["restores/todo.yaml"] = "stack: todo\nsnapshot: deploy-20261113-150405-aaaaaaa\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c04444"
	f.calls = nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := f.called("zfs set garrison:restored=c0c0c0c0c0c04444 garrison/ns/homepage/stacks/todo"); len(got) != 1 {
		t.Errorf("not restored: %v", f.calls)
	}
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage" {
		t.Errorf("deployed %q after the restore, want todo", got)
	}
	// It is done: the next sync leaves it alone.
	f.calls = nil
	c.restoreTried = nil
	c.syncApps(ctx, false, apps)
	if got := f.called("kubectl scale deployment"); len(got) != 0 {
		t.Errorf("restored twice: %v", got)
	}
	// Nor when whether it was done cannot be read, as right after a
	// restart: restoring again would lose what was written since.
	f.calls, f.zfsAway = nil, true
	c.restoreTried = nil
	if _, errs := c.syncApps(ctx, false, apps); len(errs) != 0 {
		t.Errorf("errs while zfs is away: %v", errs)
	}
	if got := f.called("kubectl scale deployment"); len(got) != 0 {
		t.Errorf("restored again while its mark could not be read: %v", got)
	}
	f.zfsAway = false

	// A request for an environment that is not deployed is reported.
	f.files["homepage/config@main"]["restores/todo.yaml"] = "stack: todo\nenvironment: dev\nsnapshot: deploy-1\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c05555"
	_, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "restores/todo.yaml: todo is not deployed in dev") {
		t.Errorf("errs = %v", errs)
	}
}

// Two restore requests for one environment: only the newer is carried
// out, and after a restart of the deployer neither runs again, though the
// mark holds only the newer's commit (review finding 01). A start that
// fails after a restore is tried again by the next sync; a restore that
// leaves data of mixed times keeps the app stopped, also through a
// restart, until a restore of it is done (finding 02).
func TestRestoresRunOnceAndNeverStartOnMixedData(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	const a, b = "a0a0a0a0a0a01111", "b0b0b0b0b0b02222"
	f.files["homepage/config@main"]["restores/a.yaml"] = "stack: todo\nsnapshot: deploy-1\n"
	f.files["homepage/config@main"]["restores/b.yaml"] = "stack: todo\nsnapshot: deploy-2\n"
	f.fileCommits = map[string]string{"restores/a.yaml": a, "restores/b.yaml": b}
	f.restoreLog = []string{b, a}
	f.commits["homepage/config@main"] = b
	f.calls = nil
	if apps, errs = c.syncApps(ctx, false, apps); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := f.called("zfs set garrison:restored="); len(got) != 1 || !strings.HasSuffix(strings.Fields(got[0])[2], b) {
		t.Errorf("restored: %v, want b's only", got)
	}
	for range 2 {
		c.restoreTried = nil // a restart
		f.calls = nil
		apps, _ = c.syncApps(ctx, true, apps)
		if got := f.called("kubectl scale deployment"); len(got) != 0 {
			t.Errorf("restored again after a restart: %v", f.called("zfs set"))
		}
	}

	// A start that fails after a restore: the next sync starts it.
	const d = "d0d0d0d0d0d04444"
	f.files["homepage/config@main"]["restores/d.yaml"] = "stack: todo\nsnapshot: deploy-3\n"
	f.fileCommits["restores/d.yaml"], f.restoreLog = d, []string{d, b, a}
	f.commits["homepage/config@main"] = d
	f.failDeploy, f.calls = "todo.homepage", nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "not started again") {
		t.Fatalf("errs = %v", errs)
	}
	f.failDeploy, f.calls = "", nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := f.deployed(); len(got) != 1 {
		t.Errorf("not started after its failed start: %v", got)
	}

	// Copies that fail and cannot be undone: it stays stopped.
	const e = "e0e0e0e0e0e05555"
	f.files["homepage/config@main"]["restores/e.yaml"] = "stack: todo\nsnapshot: deploy-4\n"
	f.fileCommits["restores/e.yaml"], f.restoreLog = e, []string{e, d, b, a}
	f.commits["homepage/config@main"] = e
	restoreEnv = func(context.Context, apply.Runner, string, *stack.Stack, string, string, string, string) error {
		return &apply.MixedError{Datasets: []string{"todo-db", "todo-files"}, Err: errors.New("rsync: disk full")}
	}
	t.Cleanup(func() { restoreEnv = apply.RestoreEnv })
	f.calls = nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "stays stopped") || apps["homepage/todo@main"].Held == "" {
		t.Fatalf("errs = %v, held %q", errs, apps["homepage/todo@main"].Held)
	}
	if got := f.deployed(); len(got) != 0 {
		t.Errorf("started on mixed data: %v", got)
	}
	f.commits["homepage/todo@main"] = "eeeeeeeeeeee5555"
	f.packages["homepage/todo/eeeeeeeeeeee"] = true
	c.restoreTried = nil
	f.calls = nil
	apps, _ = c.syncApps(ctx, true, apps) // a restart, and a new commit
	if got := f.deployed(); len(got) != 0 {
		t.Errorf("started on mixed data after a restart: %v", got)
	}
	// A restore that works starts it again.
	restoreEnv, f.calls = apply.RestoreEnv, nil
	c.restoreTried = nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 0 || apps["homepage/todo@main"].Held != "" || len(f.deployed()) == 0 {
		t.Errorf("after a restore that worked: errs %v, held %q, deployed %v", errs, apps["homepage/todo@main"].Held, f.deployed())
	}
}

// A deploy that keeps failing is tried at every sync. Its data is
// snapshotted before the first try only: a snapshot before each one would
// prune every earlier deploy's away, the one from before this deploy too.
func TestAFailingRedeployIsSnapshottedOnce(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	f.commits["homepage/todo@main"] = "eeeeeeeeeeee5555"
	f.packages["homepage/todo/eeeeeeeeeeee"] = true
	f.failDeploy, f.calls = "todo.homepage", nil
	for range 3 {
		if apps, errs = c.syncApps(ctx, false, apps); len(errs) != 1 {
			t.Fatalf("errs of a failing deploy = %v", errs)
		}
	}
	const snapshot = "zfs snapshot -r garrison/ns/homepage/stacks/todo@deploy-"
	if got := f.called(snapshot); len(got) != 1 || !strings.HasSuffix(got[0], "-eeeeeee") {
		t.Errorf("snapshots before 3 tries of one deploy: %v", got)
	}
	if a := apps["homepage/todo@main"]; a.Commit != "aaaaaaaaaaaa1111" {
		t.Errorf("recorded at %s, though the deploy failed", a.Commit)
	}
	// It deploys at last, from the snapshot taken before its first try.
	f.failDeploy, f.calls = "", nil
	if apps, errs = c.syncApps(ctx, false, apps); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage" || len(f.called(snapshot)) != 0 {
		t.Errorf("deployed %q, snapshots %v", got, f.called(snapshot))
	}
	// The next deploy is another one: snapshotted again.
	f.commits["homepage/todo@main"] = "ffffffffffff6666"
	f.packages["homepage/todo/ffffffffffff"] = true
	f.calls = nil
	if _, errs = c.syncApps(ctx, false, apps); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := f.called(snapshot); len(got) != 1 || !strings.HasSuffix(got[0], "-fffffff") {
		t.Errorf("snapshots before the next deploy: %v", got)
	}
}

// A forced sync deploys every environment again, once. What it could not
// deploy is tried again by the syncs after it, which leave the rest alone.
func TestAForcedSyncOfAppsIsNotRepeatedForWhatDeployed(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	f.packages["homepage/todo/bbbbbbbbbbbb"] = true
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 || len(apps) != 2 {
		t.Fatalf("apps = %v, errs = %v", apps, errs)
	}
	dev := apps["homepage/todo@dev"].Stack
	// The deployer starts again, and dev does not deploy.
	f.failDeploy, f.calls = dev, nil
	apps, errs = c.syncApps(ctx, true, apps)
	if got := f.deployed(); len(errs) != 1 || !slices.Equal(slices.Sorted(slices.Values(got)), []string{dev, "todo.homepage"}) {
		t.Fatalf("the forced sync tried %v, errs = %v", got, errs)
	}
	// The syncs after it try dev alone, and take no snapshot of anything.
	for range 2 {
		f.calls = nil
		apps, errs = c.syncApps(ctx, false, apps)
		if got := f.deployed(); len(errs) != 1 || !slices.Equal(got, []string{dev}) || len(f.called("zfs snapshot")) != 0 {
			t.Errorf("the sync after it tried %v and took %v, errs = %v", got, f.called("zfs snapshot"), errs)
		}
	}
	// Once it can, dev is deployed again although it is at its commit.
	f.failDeploy, f.calls = "", nil
	if apps, errs = c.syncApps(ctx, false, apps); len(errs) != 0 || !slices.Equal(f.deployed(), []string{dev}) {
		t.Errorf("deployed %v once dev could, errs = %v", f.deployed(), errs)
	}
	f.calls = nil
	if _, errs = c.syncApps(ctx, false, apps); len(errs) != 0 || len(f.deployed()) != 0 {
		t.Errorf("deployed %v with nothing left to do, errs = %v", f.deployed(), errs)
	}
}

func TestTheFeedGetsDeploysWaitsAndRemovals(t *testing.T) {
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	apps, _ := c.syncApps(ctx, false, map[string]App{})
	// A second sync changes nothing: the wait is in the feed once.
	apps, _ = c.syncApps(ctx, false, apps)
	f.packages["homepage/todo/bbbbbbbbbbbb"] = true
	apps, _ = c.syncApps(ctx, false, apps)
	delete(f.commits, "homepage/todo@dev")
	c.syncApps(ctx, false, apps)

	var got []string
	for _, e := range feed.All() {
		if e.Source != events.SourceDeployer || e.Unit != "homepage" {
			t.Errorf("%+v", e)
		}
		got = append(got, e.Kind+" "+e.Status+" "+e.Repo+"@"+e.Commit[:min(4, len(e.Commit))])
	}
	// dev waited first; its deploy is an event of its own, after.
	want := "deploy waiting todo@bbbb|deploy ok todo@aaaa|deploy ok todo@bbbb|undeploy ok todo@"
	if strings.Join(got, "|") != want {
		t.Errorf("feed:\n%s\nwant\n%s", strings.Join(got, "|"), want)
	}
	var dev []string
	for _, e := range feed.All() {
		if e.Commit == "bbbbbbbbbbbb2222" {
			dev = append(dev, e.Title)
		}
	}
	if len(dev) != 2 || !strings.Contains(dev[0], "waits for its image") || !strings.HasPrefix(dev[1], "deployed homepage/todo@dev") {
		t.Errorf("dev's entries: %q", dev)
	}
}

// A repo with many branches, say many open proposals, keeps its
// environments.
func TestEnvironmentsSurviveManyBranches(t *testing.T) {
	c, f := setupApps(t)
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 || apps["homepage/todo@main"].Stack != "todo.homepage" {
		t.Fatalf("apps %+v, errs %v", apps, errs)
	}
	f.mu.Lock()
	for i := range 60 {
		f.commits[fmt.Sprintf("homepage/todo@change/alice-%02d", i)] = fmt.Sprintf("%012d", i)
	}
	f.mu.Unlock()
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if _, ok := apps["homepage/todo@main"]; !ok {
		t.Errorf("main is gone: %+v", apps)
	}
	if rm := f.called("kubectl delete deployments"); len(rm) != 0 {
		t.Errorf("took down %v", rm)
	}
}

// A private environment is deployed with its ingress key: the same on every
// deploy, and each environment's its own.
func TestPrivateEnvironmentsGetTheirIngressKey(t *testing.T) {
	c, f := setupApps(t)
	f.packages["homepage/todo/bbbbbbbbbbbb"] = true
	if _, errs := c.syncApps(context.Background(), false, map[string]App{}); len(errs) != 0 {
		t.Fatal(errs)
	}
	main, dev := c.ingressKey("todo.homepage"), c.ingressKey("dev-todo.homepage")
	if len(main) != 32 || main == dev || main != c.ingressKey("todo.homepage") {
		t.Fatalf("keys %q and %q", main, dev)
	}
	for stack, key := range map[string]string{"todo.homepage": main, "dev-todo.homepage": dev} {
		if got := f.composes[stack]; !strings.Contains(got, "name: GARRISON_INGRESS_KEY\n              value: "+key) || !strings.Contains(got, "X-Garrison-Ingress: "+key) {
			t.Errorf("%s deployed without its key:\n%s", stack, got)
		}
	}
	if strings.Contains(f.composes["dev-todo.homepage"], main) {
		t.Error("dev was given main's key")
	}
}

// The main environment gets a stored secret, decrypted with the unit's
// key; other environments, running code not yet merged, do not. A changed
// secret changes main's spec, so main redeploys and the others do not.
func TestOnlyMainGetsStoredSecrets(t *testing.T) {
	ctx := context.Background()
	cfg := t.TempDir()
	os.MkdirAll(filepath.Join(cfg, "secrets"), 0o700)
	os.WriteFile(filepath.Join(cfg, "secrets", "api-key.yaml"), []byte("value: ENC[v1]\n"), 0o600)
	keys := t.TempDir()
	os.WriteFile(filepath.Join(keys, "todo.txt"), []byte("AGE-SECRET-KEY-1X\n"), 0o600)
	var decrypted []string
	c := &Config{Domain: "home.test", Keys: &secrets.Keys{Dir: keys, Run: func(_ context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		if name != "sops" || args[0] != "decrypt" || !slices.Contains(env, "SOPS_AGE_KEY_FILE="+filepath.Join(keys, "todo.txt")) {
			t.Fatalf("ran %s %v %v", name, args, env)
		}
		decrypted = append(decrypted, string(stdin))
		return []byte("value: the key\n"), nil
	}}}
	s, err := stack.ParseIn([]byte("source: app\nentrypoint: web\nservices:\n  web: { image: x/y:1, port: 80, secrets: [api-key, other] }\nenvironments:\n  main: {}\n  dev: {}\n"), "todo", "todo")
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.options(ctx, s, "main", "c1", nil, cfg)
	if err != nil || o.Secrets["api-key"].Value != "the key" || len(o.Secrets) != 1 || o.Secrets["api-key"].Version == "" {
		t.Fatalf("main: %+v %v", o.Secrets, err)
	}
	if o, err := c.options(ctx, s, "dev", "c1", nil, cfg); err != nil || o.Secrets != nil || len(decrypted) != 1 {
		t.Errorf("dev got stored secrets: %+v %v", o.Secrets, err)
	}

	before := mainSpec("f", storedSecrets(cfg, s))
	os.WriteFile(filepath.Join(cfg, "secrets", "api-key.yaml"), []byte("value: ENC[v2]\n"), 0o600)
	if after := mainSpec("f", storedSecrets(cfg, s)); after == before || mainSpec("f", nil) != "f" {
		t.Error("a changed secret does not change main's spec")
	}

	// The deployer on the host has no keys: it leaves such apps alone.
	c.Keys = nil
	if _, err := c.options(ctx, s, "main", "c1", nil, cfg); !errors.Is(err, errNoKeys) {
		t.Errorf("without keys: %v", err)
	}
}

// {{members}} is the unit's people, from members.yaml: rendered into a
// service's env, and part of the stack's spec, so a change redeploys it.
func TestTheUnitsPeople(t *testing.T) {
	cfg := t.TempDir()
	os.WriteFile(filepath.Join(cfg, "members.yaml"), []byte("# who\nadmins: [alice]\nmembers: [bob, alice, \"../x\"]\n"), 0o644)
	if got := unitPeople(cfg); strings.Join(got, ",") != "alice,bob" {
		t.Errorf("people: %v", got)
	}
	if got := unitPeople(t.TempDir()); got != nil {
		t.Errorf("no members.yaml: %v", got)
	}
	c := &Config{Domain: "home.test"}
	s, err := stack.ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: x/y:1, port: 80, env: { WRITERS: \"{{members}}\" } }\nenvironments:\n  main: {}\n"), "media", "files")
	if err != nil {
		t.Fatal(err)
	}
	o, err := c.options(context.Background(), s, "main", "c1", nil, cfg)
	if err != nil || strings.Join(o.Members, ",") != "alice,bob" {
		t.Fatalf("options: %v %v", o.Members, err)
	}
}

// A snapshot on request: of a deployed environment, named manual-<time>,
// recorded in the feed with who asked; none of an environment not there.
func TestASnapshotOnRequest(t *testing.T) {
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if err := c.writeState(State{Stacks: map[string]string{}, Apps: apps}); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	name, err := c.TakeSnapshot(ctx, "homepage", "todo", "alice")
	if err != nil || !strings.HasPrefix(name, "manual-") {
		t.Fatalf("%q %v", name, err)
	}
	if got := f.called("zfs snapshot -r garrison/ns/homepage/stacks/todo@" + name); len(got) != 1 {
		t.Errorf("calls = %v", f.calls)
	}
	es, _ := feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}})
	if len(es) == 0 || es[0].Kind != events.KindSnapshot || es[0].Actor != "alice" || !strings.Contains(es[0].Title, "alice took the snapshot "+name+" of todo") {
		t.Errorf("feed: %+v", es)
	}
	for _, c2 := range [][2]string{{"homepage", "nothing"}, {"other", "todo"}, {"../x", "todo"}} {
		if _, err := c.TakeSnapshot(ctx, c2[0], c2[1], "alice"); !errors.Is(err, ErrNoEnvironment) {
			t.Errorf("%v: %v", c2, err)
		}
	}
}

// TestAStacksJobsRunAtItsDeploys: a stack's jobs run at each deploy and are
// told in the feed; one that fails before the rollout stops it, and is not
// tried again until the commit or the stack changes.
func TestAStacksJobsRunAtItsDeploys(t *testing.T) {
	apply.JobPoll = time.Millisecond
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	cfg := f.files["homepage/config@main"]
	cfg["stacks/todo.yaml"] = todoStack + "jobs:\n  schema: { service: db, command: [psql, -c, 'ALTER TABLE todos ADD COLUMN IF NOT EXISTS due date'] }\n"
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if !slices.Equal(f.jobs, []string{"job-schema"}) || len(f.deployed()) != 1 {
		t.Fatalf("jobs %v, deployed %v", f.jobs, f.deployed())
	}
	var job []events.Event
	for _, e := range feed.All() {
		if e.Kind == events.KindJob {
			job = append(job, e)
		}
	}
	if len(job) != 1 || job[0].Status != events.StatusOK || !strings.Contains(job[0].Title, "job schema of todo.homepage ran before the rollout at aaaaaaa") ||
		job[0].Detail != "the log of job/job-schema" {
		t.Errorf("feed: %+v", job)
	}

	// A new commit whose job fails: not rolled out, and not tried at every sync.
	f.commits["homepage/todo@main"] = "dddddddddddd4444"
	f.packages["homepage/todo/dddddddddddd"] = true
	f.failJobs = map[string]bool{"job-schema": true}
	f.calls, f.jobs = nil, nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "job schema (before): it failed (BackoffLimitExceeded)") {
		t.Errorf("errs = %v", errs)
	}
	if len(f.deployed()) != 0 || apps["homepage/todo@main"].Commit != "aaaaaaaaaaaa1111" {
		t.Errorf("rolled out past its failed job: %v %+v", f.deployed(), apps["homepage/todo@main"])
	}
	f.calls, f.jobs = nil, nil
	apps, _ = c.syncApps(ctx, false, apps)
	if len(f.jobs) != 0 {
		t.Errorf("the failed job ran again at the next sync: %v", f.jobs)
	}
	// Fixed in the stack: it runs again, and the new commit rolls out.
	delete(f.failJobs, "job-schema")
	cfg["stacks/todo.yaml"] = todoStack + "jobs:\n  schema: { service: db, command: [psql, -c, 'SELECT 1'] }\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c09999"
	f.calls, f.jobs = nil, nil
	apps, _ = c.syncApps(ctx, false, apps)
	if !slices.Equal(f.jobs, []string{"job-schema"}) || apps["homepage/todo@main"].Commit != "dddddddddddd4444" {
		t.Errorf("jobs %v, main %+v", f.jobs, apps["homepage/todo@main"])
	}
}

// TestAMigrationsRunStepRunsOnce: a run step runs its script once, after a
// snapshot, also when the deployer starts again and runs the migration
// anew.
func TestAMigrationsRunStepRunsOnce(t *testing.T) {
	apply.JobPoll = time.Millisecond
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	apps, _ := c.syncApps(ctx, false, map[string]App{})
	cfg := f.files["homepage/config@main"]
	cfg["migrations/due.yaml"] = "steps:\n  - run: { stack: todo, service: db, command: [psql, -c, 'UPDATE todos SET due = now()'] }\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c06666"
	f.calls, f.jobs = nil, nil
	apps, errs := c.syncApps(ctx, false, apps)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(f.jobs) != 1 || !strings.HasPrefix(f.jobs[0], "job-run-") {
		t.Fatalf("jobs %v", f.jobs)
	}
	if i := slices.IndexFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "zfs snapshot") }); i < 0 ||
		i > slices.IndexFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "kubectl delete job job-run-") }) {
		t.Errorf("no snapshot before the run:\n%s", strings.Join(f.calls, "\n"))
	}
	// The deployer starts again: it forgets which migrations ran, but not
	// the run step.
	c.migrated = nil
	f.calls, f.jobs = nil, nil
	c.syncApps(ctx, false, apps)
	if len(f.jobs) != 0 {
		t.Errorf("the run step ran again after a restart: %v", f.jobs)
	}
	var done string
	for _, e := range feed.All() {
		if e.Kind == events.KindMigration && e.Status == events.StatusOK {
			done = e.Detail
		}
	}
	if !strings.Contains(done, "ran psql already") {
		t.Errorf("the second time says %q", done)
	}
}

func TestAMigrationHoldsItsStacksAndRunsItsStepsInOrder(t *testing.T) {
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	apps, errs := c.syncApps(ctx, false, map[string]App{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	// A changed stack that a migration applies: deployed by it, once.
	cfg := f.files["homepage/config@main"]
	cfg["stacks/todo.yaml"] = strings.Replace(todoStack, "port: 8080 }", "port: 8081 }", 1)
	cfg["migrations/todo.yaml"] = "steps:\n  - apply: { stack: todo }\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c06666"
	f.calls = nil
	apps, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := strings.Join(f.deployed(), " "); got != "todo.homepage" {
		t.Errorf("deployed %q, want todo once, by the migration", got)
	}
	f.calls = nil
	apps, _ = c.syncApps(ctx, false, apps)
	if got := f.deployed(); len(got) != 0 {
		t.Errorf("deployed again after the migration: %v", got)
	}

	// A step that fails stops it: the apply after it waits, and so does the
	// stack it holds.
	cfg["stacks/todo.yaml"] = strings.Replace(todoStack, "port: 8080 }", "port: 8082 }", 1)
	cfg["migrations/todo.yaml"] = "steps:\n  - move: { stack: todo, to: node2 }\n  - apply: { stack: todo }\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c07777"
	f.calls = nil
	_, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "migrations/todo.yaml: step 1: ") {
		t.Errorf("errs = %v", errs)
	}
	if got := f.deployed(); len(got) != 0 {
		t.Errorf("deployed past a failed step: %v", got)
	}
	var titles []string
	for _, e := range feed.All() {
		if e.Kind == events.KindMigration && e.Status != events.StatusRunning {
			titles = append(titles, e.Title)
		}
	}
	if len(titles) != 2 || !strings.Contains(titles[0], "migration migrations/todo.yaml done: 1 steps") ||
		!strings.Contains(titles[1], "migration migrations/todo.yaml stopped at step 1 of 2") {
		t.Errorf("feed: %q", titles)
	}

	// A migration that is no migration holds nothing and is reported.
	cfg["migrations/todo.yaml"] = "steps: []\n"
	f.commits["homepage/config@main"] = "c0c0c0c0c0c08888"
	_, errs = c.syncApps(ctx, false, apps)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "a migration needs steps") {
		t.Errorf("errs = %v", errs)
	}
}

func TestAnotherUnitsShareFollowsItsPublishes(t *testing.T) {
	c, _ := setupApps(t)
	pubs := map[string][]agents.Publish{}
	_ = pubs
	s := &stack.Stack{Unit: "cinema", Name: "jellyfin", Services: map[string]stack.Service{"web": {Volumes: map[string]stack.Volume{
		"movies": {Share: "downloads/movies", Path: "/media"}, "own": {Share: "media"}}}}}
	cache := map[string][]agents.Publish{"downloads": nil}
	got, dropped := c.withPublishes(context.Background(), s, cache)
	if len(dropped) != 1 || dropped[0] != "downloads/movies" || len(got.Services["web"].Volumes) != 1 || len(s.Services["web"].Volumes) != 2 {
		t.Errorf("not published: dropped %v, volumes %v", dropped, got.Services["web"].Volumes)
	}
	cache["downloads"] = []agents.Publish{{Share: "movies", To: []string{"cinema"}}}
	got, dropped = c.withPublishes(context.Background(), s, cache)
	if len(dropped) != 0 || !got.Services["web"].Volumes["movies"].Readonly || got.Services["web"].Volumes["own"].Readonly {
		t.Errorf("published read-only: %v %+v", dropped, got.Services["web"].Volumes)
	}
	if sig := shareSig(got); sig != "web/movies=downloads/movies:ro" {
		t.Errorf("sig %q", sig)
	}
}

// A unit made a moment ago has no config until the gateway sets it up:
// nothing to report then. A unit whose apps run and whose config is gone
// is in the feed.
func TestANewUnitWithoutConfigIsNoFailure(t *testing.T) {
	c, f := setupApps(t)
	feed := &events.Memory{}
	c.Events = feed
	ctx := context.Background()
	f.missing = map[string]bool{"homepage/config": true}
	if _, errs := c.syncApps(ctx, false, map[string]App{}); len(errs) > 0 || len(feed.All()) > 0 {
		t.Errorf("a unit without config yet: %v %+v", errs, feed.All())
	}
	f.missing = nil
	apps, _ := c.syncApps(ctx, false, map[string]App{})
	f.missing = map[string]bool{"homepage/config": true}
	kept, errs := c.syncApps(ctx, false, apps)
	if len(errs) != 1 || len(kept) != len(apps) {
		t.Errorf("its config gone: %v, %d of %d apps kept", errs, len(kept), len(apps))
	}
	last := feed.All()[len(feed.All())-1]
	if last.Status != events.StatusFailed || !strings.Contains(last.Title, "fetch homepage/config") {
		t.Errorf("not in the feed: %+v", last)
	}
}
