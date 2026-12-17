package gateway

import (
	"context"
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
	m := &Members{Gitea: g, Events: &feed}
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
	m := &Members{Gitea: g}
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
