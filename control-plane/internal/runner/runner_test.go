package runner

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/gitserver"
)

func TestGlobAndWants(t *testing.T) {
	for _, c := range []struct {
		pat, name string
		want      bool
	}{
		{"**", "feature/x", true}, {"main", "main", true}, {"main", "dev", false},
		{"feature/*", "feature/x", true}, {"feature/*", "feature/x/y", false},
		{"feature/**", "feature/x/y", true}, {"**/*.md", "docs/a/b.md", true}, {"**/*.md", "b.go", false},
		{"kubernetes.yaml", "kubernetes.yaml", true}, {"kubernetes.yaml", "x/kubernetes.yaml", false},
	} {
		if got := Glob(c.pat, c.name); got != c.want {
			t.Errorf("Glob(%q, %q) = %v", c.pat, c.name, got)
		}
	}
	f, err := Parse([]byte("on:\n  push:\n    branches: [main]\n    paths-ignore: [kubernetes.yaml]\nsteps:\n  - {name: b, image: alpine, run: echo}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !f.Wants("main", nil) || f.Wants("dev", nil) || f.Wants("main", []string{"kubernetes.yaml"}) || !f.Wants("main", []string{"kubernetes.yaml", "main.go"}) {
		t.Fatal("Wants")
	}
	for _, bad := range []string{"steps: []", "steps:\n  - {image: alpine}", "stepz: []", "steps:\n  - {image: --privileged, run: x}"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q parses", bad)
		}
	}
}

// fakeEngine records the jobs and fails a step whose script says fail.
type fakeEngine struct {
	jobs    []Job
	removed []string
}

func (d *fakeEngine) Start(ctx context.Context, j Job) error {
	d.jobs = append(d.jobs, j)
	return nil
}

func (d *fakeEngine) Step(ctx context.Context, name string, i int, out io.Writer) error {
	script := d.jobs[len(d.jobs)-1].Steps[i].Script
	fmt.Fprintf(out, "ran %q\n", script)
	if strings.Contains(script, "fail") {
		return fmt.Errorf("exit status 1")
	}
	return nil
}

func (d *fakeEngine) Remove(ctx context.Context, name string) error {
	d.removed = append(d.removed, name)
	return nil
}

func TestBuild(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, _ := gitserver.OpenStore(filepath.Join(dir, "db"))
	defer st.Close()
	s := &gitserver.Server{Store: st, Root: filepath.Join(dir, "repos"), ServiceKey: "k", URL: "https://git.garrison.example.com"}
	hs := httptest.NewServer(s.Handler())
	defer hs.Close()
	git := &gitserver.Client{URL: hs.URL, ServiceKey: "k"}
	git.PutUnit(ctx, "todo", gitserver.UnitIn{})
	git.PutRepo(ctx, "todo", "app", gitserver.RepoIn{})
	build := "on:\n  push:\n    branches: [\"**\"]\nsteps:\n  - name: test\n    image: alpine:3.25\n    run: echo test\n  - name: push\n    image: moby/buildkit\n    run: echo push $SHA\n    env: {X: y}\n"
	c, err := git.Commit(ctx, "todo", "app", gitserver.CommitIn{Message: "m", Files: []gitserver.FileChange{{Path: File, Content: []byte(build)}}})
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeEngine{}
	r := &Runner{Git: git, Engine: d, GitURL: "http://git", Registry: "git.garrison.example.com"}
	r.build(ctx, gitserver.Event{Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Branch: "main", After: c.SHA})
	builds, _ := git.Builds(ctx, "todo", "app")
	if len(builds) != 1 || builds[0].State != gitserver.Success || len(builds[0].Steps) != 2 || builds[0].Steps[1].State != gitserver.Success {
		t.Fatalf("builds: %+v", builds)
	}
	checks, _ := git.Checks(ctx, "todo", "app", c.SHA)
	if len(checks) != 1 || checks[0].Context != "build" || checks[0].State != gitserver.Success {
		t.Fatalf("checks: %+v", checks)
	}
	logText, _ := git.Log(ctx, builds[0].ID)
	if !strings.Contains(logText, "==> push (moby/buildkit)") || !strings.Contains(logText, `ran "echo push $SHA"`) {
		t.Fatalf("log:\n%s", logText)
	}
	step := d.jobs[0].Steps[1]
	if step.Env["SHA"] != c.SHA || step.Env["REGISTRY_USER"] != "todo-builder" || step.Env["X"] != "y" || step.Image != "moby/buildkit" {
		t.Errorf("the second step: %+v", step)
	}
	if _, leaked := d.jobs[0].Steps[0].Env["X"]; leaked {
		t.Error("one step's env reaches another")
	}
	if len(d.removed) != 1 || d.removed[0] != "garrison-build-1" {
		t.Errorf("removed: %v", d.removed)
	}
	// The build's token is gone once it ended.
	tokens, _ := git.Tokens(ctx, "todo-builder")
	if len(tokens) != 0 {
		t.Fatalf("tokens left: %+v", tokens)
	}
	// A failing step: failure, the next skipped.
	c2, _ := git.Commit(ctx, "todo", "app", gitserver.CommitIn{Message: "m", Files: []gitserver.FileChange{{Path: File, Content: []byte(strings.Replace(build, "echo test", "fail", 1))}}})
	r.build(ctx, gitserver.Event{Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Branch: "main", Before: c.SHA, After: c2.SHA})
	b, _ := git.Build(ctx, 2)
	if b.State != gitserver.Failure || b.Steps[1].State != "skipped" {
		t.Fatalf("a failing build: %+v", b.Build)
	}
	// The same push again, as after the runner started anew: no second build.
	r.build(ctx, gitserver.Event{Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Branch: "main", Before: c.SHA, After: c2.SHA})
	if all, _ := git.Builds(ctx, "todo", "app"); len(all) != 2 {
		t.Fatalf("a push seen again was built again: %d builds", len(all))
	}
	// No build file: nothing.
	c3, _ := git.Commit(ctx, "todo", "app", gitserver.CommitIn{Message: "m", Files: []gitserver.FileChange{{Path: File, Delete: true}}})
	r.build(ctx, gitserver.Event{Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Branch: "main", After: c3.SHA})
	if all, _ := git.Builds(ctx, "todo", "app"); len(all) != 2 {
		t.Fatalf("a build without a build file: %d", len(all))
	}
	_ = time.Second
}
