package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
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

// An agent reads why a build failed: the end of the log, of a change or a
// branch, as the person may.
func TestAgentsReadTheBuildLog(t *testing.T) {
	ctx := context.Background()
	env, g := newGit(t)
	env.Person("alice", false)
	env.Person("bob", false)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "app", map[string]string{"main.go": "package main\n"})
	ch := env.Change("alice", "todo", "app", "change/alice-1", "One", "", map[string]string{"a.txt": "1\n"})
	tools := &Tools{Git: g}
	read := func(who, in string) (string, error) {
		return tools.Call(ctx, Person{Name: who}, nil, "build_log", json.RawMessage(in))
	}
	if out, err := read("alice", `{"unit":"todo","repo":"app","number":1}`); err != nil || !strings.Contains(out, "No build of todo/app#1 yet") {
		t.Errorf("before its build: %v %s", err, out)
	}
	b, err := env.Git.StartBuild(ctx, "todo", "app", gitserver.BuildIn{SHA: ch.HeadSHA, Branch: "change/alice-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Git.AppendLog(ctx, b.ID, []byte(strings.Repeat("step\n", 300)+"pattern templates/*.html: no matching files found\n")); err != nil {
		t.Fatal(err)
	}
	env.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Failure})
	for _, in := range []string{`{"unit":"todo","repo":"app","number":1}`, `{"unit":"todo","repo":"app","branch":"change/alice-1","lines":5}`} {
		out, err := read("alice", in)
		if err != nil || !strings.Contains(out, "no matching files found") || !strings.Contains(out, "older lines left out") || !strings.Contains(out, ": failure") {
			t.Errorf("%s: %v %s", in, err, out)
		}
	}
	// A private repo's log is for those who may read the repo.
	private := true
	if _, err := env.Git.PutRepo(ctx, "todo", "app", gitserver.RepoIn{Private: &private}); err != nil {
		t.Fatal(err)
	}
	if out, err := read("bob", `{"unit":"todo","repo":"app","number":1}`); err == nil {
		t.Errorf("bob, of another unit, reads it: %s", out)
	}
}

// An agent without grants has no account in the Git server: it is told so,
// and does not wait at Garrison's pages for one.
func TestAnAgentWithoutAnAccountIsToldSo(t *testing.T) {
	ctx := context.Background()
	env, g := newGit(t)
	tools := &Tools{Git: g, Browser: &Browser{Domain: "example.com"}}
	sentry := &agents.Agent{Unit: PlatformUnit, Name: "sentry"}
	for _, u := range []string{"https://garrison.example.com/c/todo/app/1", "https://app.garrison.example.com/"} {
		if err := tools.opensGarrison(ctx, sentry, u); err == nil || !strings.Contains(err.Error(), "build_log") {
			t.Errorf("%s: %v", u, err)
		}
	}
	if err := tools.opensGarrison(ctx, sentry, "https://todo.example.com/"); err != nil {
		t.Errorf("an app: %v", err)
	}
	if _, err := env.Git.PutAccount(ctx, AgentAccount(sentry), gitserver.AccountIn{Kind: gitserver.KindAgent, Email: "s@agents.invalid", FullName: AccountPrefix + sentry.ID()}); err != nil {
		t.Fatal(err)
	}
	if err := tools.opensGarrison(ctx, sentry, "https://garrison.example.com/"); err != nil {
		t.Errorf("with an account: %v", err)
	}
}
