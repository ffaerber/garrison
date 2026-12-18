package gateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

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

// A build is followed as it runs: its log as it grows, its state, and its
// end, as Server-Sent Events, from where the page's log ended.
func TestABuildIsFollowedAsItRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	env, g := newGit(t)
	env.Person("alice", false)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "app", map[string]string{"page.html": "<h1>Todo</h1>"})
	env.Repo("todo", "site", map[string]string{"index.html": "hi"})
	main := env.Write("todo", "app", "main", "A second commit", map[string]string{"README.md": "todo"})
	b, err := env.Git.StartBuild(ctx, "todo", "app", gitserver.BuildIn{SHA: main, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	first := "go vet ./...\n"
	env.Git.AppendLog(ctx, b.ID, []byte(first))
	env.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Running})

	if _, err := g.BuildStream(ctx, "alice", "todo", "site", b.ID, 0); !errors.Is(err, gitserver.ErrNotFound) {
		t.Errorf("under another repo: %v", err)
	}
	body, err := g.BuildStream(ctx, "alice", "todo", "app", b.ID, int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	type ev struct{ id, kind, data string }
	got := make(chan ev, 20)
	go func() {
		defer close(got)
		sc := bufio.NewScanner(body)
		var e ev
		for sc.Scan() {
			l := sc.Text()
			switch {
			case l == "":
				if e.kind != "" {
					got <- e
				}
				e = ev{}
			case strings.HasPrefix(l, "id: "):
				e.id = l[4:]
			case strings.HasPrefix(l, "event: "):
				e.kind = l[7:]
			case strings.HasPrefix(l, "data: "):
				e.data = l[6:]
			}
		}
	}()
	next := func(kind string) ev {
		t.Helper()
		for e := range got {
			if e.kind == kind {
				return e
			}
		}
		t.Fatalf("no %s event", kind)
		return ev{}
	}
	if e := next("build"); !strings.Contains(e.data, `"state":"running"`) {
		t.Errorf("first build event: %s", e.data)
	}
	// Output appended now comes at once, and only what is new.
	env.Git.AppendLog(ctx, b.ID, []byte("go test ./...\nok\n"))
	e := next("log")
	if e.data != `"go test ./...\nok\n"` || e.id != fmt.Sprint(len(first)+len("go test ./...\nok\n")) {
		t.Errorf("log event: id %s data %s", e.id, e.data)
	}
	env.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Success})
	if e := next("build"); !strings.Contains(e.data, `"state":"success"`) {
		t.Errorf("last build event: %s", e.data)
	}
	next("end")
}
