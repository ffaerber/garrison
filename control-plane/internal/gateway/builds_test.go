package gateway

import (
	"context"
	"errors"
	"testing"

	"garrison/control-plane/internal/gitserver"
)

// A change's builds are those of its head commit, and a build's page
// reads it with its log, only under its own repo.
func TestTheBuildsOfAChange(t *testing.T) {
	ctx := context.Background()
	env, g := newGit(t)
	env.Person("alice", false)
	env.Person("bob", false)
	env.Unit("todo", []string{"alice"}, []string{"bob"})
	env.Repo("todo", "app", map[string]string{"page.html": "<h1>Todo</h1>"})
	env.Repo("todo", "site", map[string]string{"index.html": "hi"})
	main := env.Write("todo", "app", "main", "A second commit", map[string]string{"README.md": "todo"})
	ch := env.Change("bob", "todo", "app", "bob-heading", "Bob's heading", "", map[string]string{"page.html": "<h1>Ours</h1>"})

	old, err := env.Git.StartBuild(ctx, "todo", "app", gitserver.BuildIn{SHA: main, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := env.Git.StartBuild(ctx, "todo", "app", gitserver.BuildIn{SHA: ch.HeadSHA, Branch: "bob-heading"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Git.AppendLog(ctx, b.ID, []byte("go test ./...\nok\n")); err != nil {
		t.Fatal(err)
	}

	list, err := g.ChangeBuilds(ctx, "bob", "todo", "app", int(ch.Number))
	if err != nil || len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("the change's builds: %v %+v (not %d)", err, list, old.ID)
	}
	got, text, err := g.BuildWithLog(ctx, "alice", "todo", "app", b.ID)
	if err != nil || got.SHA != ch.HeadSHA || text != "go test ./...\nok\n" {
		t.Errorf("the build: %v %+v %q", err, got, text)
	}
	if _, _, err := g.BuildWithLog(ctx, "alice", "todo", "site", b.ID); !errors.Is(err, gitserver.ErrNotFound) {
		t.Errorf("under another repo: %v", err)
	}
}
