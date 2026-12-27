package runner

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"garrison/control-plane/internal/gitserver"
)

// A runner restarted in the middle of a build, minutes after it began.
func TestABuildCutOffByARestartIsBuilt(t *testing.T) {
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
	c, err := git.Commit(ctx, "todo", "app", gitserver.CommitIn{Message: "m", Files: []gitserver.FileChange{{Path: File,
		Content: []byte("on:\n  push:\n    branches: [\"**\"]\nsteps:\n  - name: test\n    image: alpine:3.25\n    run: echo test\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	// The run before began it, and was gone.
	git.StartBuild(ctx, "todo", "app", gitserver.BuildIn{SHA: c.SHA, Branch: "main", Once: true})
	r := &Runner{Git: git, Engine: &fakeEngine{}, GitURL: "http://git", Registry: "git.garrison.example.com"}
	r.build(ctx, gitserver.Event{Kind: gitserver.EvPush, Unit: "todo", Repo: "app", Branch: "main", After: c.SHA})
	builds, _ := git.Builds(ctx, "todo", "app")
	if builds[0].State != gitserver.Success {
		t.Errorf("after the restart: %d builds, the newest %s", len(builds), builds[0].State)
	}
	if len(builds) != 2 || builds[1].State != gitserver.Errored {
		t.Errorf("the one cut off: %+v", builds)
	}
}
