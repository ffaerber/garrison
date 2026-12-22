package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
)

// Lists merge entry by entry: what head adds and removes, applied to base.
func TestMergeLists(t *testing.T) {
	from := "- name: a\n- name: b\n"
	head := "- name: a\n- name: c\n"            // removed b, added c
	base := "- name: a\n- name: b\n- name: d\n" // another change added d
	out, ok := mergeLists(from, head, base)
	if !ok || out != "- name: a\n- name: d\n- name: c\n" {
		t.Errorf("list: %v %q", ok, out)
	}
	// A new file on both sides (from empty): base's, and head's added.
	if out, ok := mergeLists("", "- name: ours\n", "- name: theirs\n"); !ok || out != "- name: theirs\n- name: ours\n" {
		t.Errorf("new on both: %v %q", ok, out)
	}
	// A map of lists, as members.yaml.
	out, ok = mergeLists("admins: [alice]\nmembers: [bob]\n", "admins: [alice]\nmembers: [bob, carol]\n", "admins: [alice, dave]\nmembers: [bob]\n")
	if !ok || out != "admins:\n    - alice\n    - dave\nmembers:\n    - bob\n    - carol\n" {
		t.Errorf("map of lists: %v %q", ok, out)
	}
	// A value both changed, each its own way: no merge.
	if _, ok := mergeLists("default: a\n", "default: b\n", "default: c\n"); ok {
		t.Error("a value changed on both sides merged")
	}
}

// mainSHA is where main of unit/repo is.
func mainSHA(env *gittest.Env, unit, repo string) string {
	bs, _ := env.Git.Branches(context.Background(), unit, repo)
	for _, b := range bs {
		if b.Name == "main" {
			return b.SHA
		}
	}
	return ""
}

// conflictOf is change n of todo/config as handleConflict is given it.
func conflictOf(env *gittest.Env, n int64, start string) conflictPR {
	ch := env.Get("todo", "config", n)
	return conflictPR{Number: int(n), Title: ch.Title, Body: ch.Body, Author: ch.Author, Head: ch.Head, HeadSHA: ch.HeadSHA,
		Base: "main", BaseSHA: mainSHA(env, "todo", "config"), MergeBase: start}
}

// A config change already on main is closed; one conflicting in its lists
// is made again on main by its author, and the old one closed.
func TestConflictsAreRepaired(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "config", map[string]string{"routines.yaml": "- name: daily\n"})
	start := mainSHA(env, "todo", "config")
	all := map[string]string{"routines.yaml": "- name: daily\n- name: weekly\n", "grants.yaml": "- agent: coder\n"}
	done := env.Change("alice", "todo", "config", "change/alice-1", "Routine weekly", "", all)                                                                   // on main already, by another
	both := env.Change("alice", "todo", "config", "change/alice-2", "Routine topics", "", map[string]string{"routines.yaml": "- name: daily\n- name: topics\n"}) // both added
	env.Write("todo", "config", "main", "Weekly", all)
	var feed events.Memory
	m := &Members{Git: g, Events: &feed}
	ctx := context.Background()
	m.handleConflict(ctx, "todo", "config", "todo/config#1", conflictOf(env, done.Number, start))
	m.handleConflict(ctx, "todo", "config", "todo/config#2", conflictOf(env, both.Number, start))
	for _, n := range []int64{done.Number, both.Number} {
		if ch := env.Get("todo", "config", n); ch.State != gitserver.Closed || len(ch.Comments) == 0 {
			t.Errorf("#%d: %s, %d comments", n, ch.State, len(ch.Comments))
		}
	}
	again := env.Changes("todo", "config", "open")
	if len(again) != 1 || again[0].Author != "alice" || again[0].Head != "change/alice-2-up" || again[0].Title != "Routine topics" ||
		env.Read("todo", "config", "routines.yaml", again[0].Head) != "- name: daily\n- name: weekly\n- name: topics\n" {
		t.Errorf("made again: %+v", again)
	}
	var titles []string
	for _, e := range feed.All() {
		titles = append(titles, e.Kind+" "+e.Status+": "+e.Title)
	}
	if strings.Join(titles, "\n") != "conflict ok: closed todo/config#1: its change is already on main\nconflict ok: replaced todo/config#2 by todo/config#3, made again on main" {
		t.Errorf("feed:\n%s", strings.Join(titles, "\n"))
	}
}

// A change that another merged meanwhile does not conflict, but has
// nothing left to do: it is closed, saying so.
func TestTheSameChangeIsClosed(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "config", map[string]string{"publishes.yaml": "[]\n"})
	one := env.Change("alice", "todo", "config", "change/alice-1", "One", "", map[string]string{"publishes.yaml": "- releases: one\n"})
	two := env.Change("alice", "todo", "config", "change/alice-2", "Two", "", map[string]string{"publishes.yaml": "- releases: two\n"})
	env.Write("todo", "config", "main", "Another change, the same", map[string]string{"publishes.yaml": "- releases: one\n"})
	m := &Members{Git: g}
	ctx := context.Background()
	if done, err := m.closeIfDone(ctx, "todo", "config", conflictOf(env, one.Number, "")); err != nil || !strings.Contains(done, "already on main") {
		t.Errorf("#1: %q %v", done, err)
	}
	if done, err := m.closeIfDone(ctx, "todo", "config", conflictOf(env, two.Number, "")); err != nil || done != "" {
		t.Errorf("#2 has its own change: %q %v", done, err)
	}
	if open := env.Changes("todo", "config", "open"); len(open) != 1 || open[0].Number != two.Number {
		t.Errorf("open: %+v", open)
	}
}

// A change that only makes a script executable is not on main while main
// has the script as it was (review finding 21).
func TestAModeChangeIsNotClosedAsDone(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "config", map[string]string{"run.sh": "echo hi\n"})
	ctx := context.Background()
	if _, err := env.Git.Commit(ctx, "todo", "config", gitserver.CommitIn{Branch: "main", NewBranch: "change/alice-1", Message: "Runnable",
		Files: []gitserver.FileChange{{Path: "run.sh", Content: []byte("echo hi\n"), Executable: true}}}); err != nil {
		t.Fatal(err)
	}
	ch, err := env.Git.As("alice").OpenChange(ctx, "todo", "config", gitserver.ChangeIn{Title: "Runnable", Head: "change/alice-1", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	env.Write("todo", "config", "main", "Another", map[string]string{"README.md": "hi\n"})
	m := &Members{Git: g}
	if done, err := m.closeIfDone(ctx, "todo", "config", conflictOf(env, ch.Number, "")); err != nil || done != "" {
		t.Errorf("closed as done: %q %v", done, err)
	}
}

// branchSHA is a branch's head commit.
func branchSHA(env *gittest.Env, unit, repo, branch string) string {
	bs, _ := env.Git.Branches(context.Background(), unit, repo)
	for _, b := range bs {
		if b.Name == branch {
			return b.SHA
		}
	}
	return ""
}

// A change into dev is made again into dev, not main; and one that edits
// a file dev has since removed is left open, for someone to decide
// (review finding 05).
func TestAChangeIntoDevIsRepairedIntoDev(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "config", map[string]string{"routines.yaml": "- name: daily\n", "grants.yaml": "- agent: coder\n"})
	env.Write("todo", "config", "dev", "Dev", map[string]string{"publishes.yaml": "[]\n"})
	start := branchSHA(env, "todo", "config", "dev")
	open := func(head string, files map[string]string) conflictPR {
		in := gitserver.CommitIn{Branch: "dev", NewBranch: head, Message: head}
		for p, c := range files {
			in.Files = append(in.Files, gitserver.FileChange{Path: p, Content: []byte(c)})
		}
		if _, err := env.Git.Commit(ctx, "todo", "config", in); err != nil {
			t.Fatal(err)
		}
		ch, err := env.Git.As("alice").OpenChange(ctx, "todo", "config", gitserver.ChangeIn{Title: head, Head: head, Base: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		return conflictPR{Number: int(ch.Number), Title: ch.Title, Author: "alice", Head: head, HeadSHA: ch.HeadSHA, Base: "dev", MergeBase: start}
	}
	topics := open("change/alice-1", map[string]string{"routines.yaml": "- name: daily\n- name: topics\n"})
	grants := open("change/alice-2", map[string]string{"grants.yaml": "- agent: coder\n- agent: scout\n"})
	env.Write("todo", "config", "dev", "Weekly", map[string]string{"routines.yaml": "- name: daily\n- name: weekly\n", "grants.yaml": ""})
	m := &Members{Git: g, Events: &events.Memory{}}
	for _, pr := range []*conflictPR{&topics, &grants} {
		pr.BaseSHA = branchSHA(env, "todo", "config", "dev")
	}
	if did, err := m.repairConflict(ctx, "todo", "config", topics); err != nil {
		t.Fatalf("%q %v", did, err)
	}
	again := env.Changes("todo", "config", "open")
	var up *gitserver.ChangeOut
	for i := range again {
		if again[i].Head == "change/alice-1-up" {
			up = &again[i]
		}
	}
	if up == nil || up.Base != "dev" || env.Read("todo", "config", "routines.yaml", up.Head) != "- name: daily\n- name: weekly\n- name: topics\n" {
		t.Errorf("made again: %+v", up)
	}
	if did, err := m.repairConflict(ctx, "todo", "config", grants); !errors.Is(err, errUnresolved) || did != "grants.yaml" {
		t.Errorf("an edit of a file dev removed: %q %v", did, err)
	}
	if ch := env.Get("todo", "config", int64(grants.Number)); ch.State != gitserver.Open {
		t.Errorf("closed: %s", ch.State)
	}
}

// list_changes says how each change's checks stand: the coder could not see
// its pipeline, and left a change for others to merge.
func TestListChangesSaysTheChecks(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "app", map[string]string{"main.go": "package main\n"})
	ch := env.Change("alice", "todo", "app", "change/alice-1", "One", "", map[string]string{"a.txt": "1\n"})
	ctx := context.Background()
	tools := &Tools{Git: g}
	list := func() string {
		out, err := tools.Call(ctx, Person{Name: "alice"}, nil, "list_changes", json.RawMessage(`{"unit":"todo"}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := list(); !strings.Contains(out, "checks: garrison/files success\n") {
		t.Errorf("before its build: %s", out)
	}
	if err := env.Git.SetCheck(ctx, "todo", "app", ch.HeadSHA, gitserver.CheckIn{Context: "build", State: gitserver.Failure}); err != nil {
		t.Fatal(err)
	}
	if out := list(); !strings.Contains(out, "build failure") {
		t.Errorf("with a failed build: %s", out)
	}
}
