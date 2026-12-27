package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/gitserver"
)

// The cards, read and done as the person: todo/config has alice's change,
// lab/app dave's; bob is an admin of todo, a member of lab.
func TestCardsAsThePersonSeesThem(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Person("eve", false)
	env.Unit("todo", []string{"alice", "bob", "carol", "dave", "frank"}, []string{"erin"})
	env.Unit("lab", []string{"dave"}, []string{"bob"})
	env.Repo("todo", "config", map[string]string{"members.yaml": "admins: [alice, bob, carol, dave, frank]\nmembers: [erin]\n", "routines.yaml": "[]\n"})
	env.Repo("lab", "config", map[string]string{"members.yaml": "admins: [dave]\nmembers: [bob]\n"})
	env.Repo("lab", "app", map[string]string{"README.md": "lab\n"})
	private := true
	rules := []gitserver.Rule{{Branch: "main", Approvals: 1, Approvers: []string{"admins"}, DismissStale: true}}
	if _, err := env.Git.PutRepo(ctx, "todo", "config", gitserver.RepoIn{Private: &private, Rules: &rules}); err != nil {
		t.Fatal(err)
	}
	ch := env.Change("alice", "todo", "config", "change/alice-1", "A screenshot every morning", "why", map[string]string{"routines.yaml": "- name: shot\n"})
	env.Change("dave", "lab", "app", "change/dave-1", "Lab", "", map[string]string{"README.md": "lab!\n"})
	review := func(who, state string) {
		t.Helper()
		if _, err := env.Git.As(who).Review(ctx, "todo", "config", ch.Number, gitserver.ReviewIn{State: state}); err != nil {
			t.Fatalf("%s %s: %v", who, state, err)
		}
	}
	// carol's approval goes stale with alice's next commit; dave takes
	// his back with a request for changes.
	review("carol", gitserver.Approved)
	head := env.Write("todo", "config", "change/alice-1", "More", map[string]string{"routines.yaml": "- name: shot\n  every: 24h\n"})
	review("dave", gitserver.Approved)
	review("dave", gitserver.Rejected)
	review("erin", gitserver.Commented)
	review("frank", gitserver.Approved)
	if err := env.Git.SetCheck(ctx, "todo", "config", head, gitserver.CheckIn{Context: ApprovalContext, State: gitserver.Pending, Description: "waits"}); err != nil {
		t.Fatal(err)
	}

	n := int(ch.Number)
	c, err := g.Card(ctx, "bob", "todo", "config", n)
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "A screenshot every morning" || c.Author != "alice" || c.Mine || c.Approved || c.NoApproval || !slices.Equal(c.Approvals, []string{"frank"}) ||
		len(c.Files) != 1 || c.Files[0].Path != "routines.yaml" || c.CheckState() != "running" || c.URL != ch.URL {
		t.Errorf("card: %+v", c)
	}
	// todo/config is private: eve does not learn that it is there.
	if _, err := g.Card(ctx, "eve", "todo", "config", n); !errors.Is(err, changes.ErrForbidden) && !errors.Is(err, gitserver.ErrNotFound) {
		t.Errorf("eve: %v", err)
	}
	if _, err := g.Card(ctx, "bob", "../x", "config", n); err == nil {
		t.Error("a bad unit was asked for")
	}
	if _, err := g.Card(ctx, "bob", "todo", "config", 99); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no such change: %v", err)
	}

	// bob is todo's admin, so alice's change waits for him; lab's is not his to approve.
	list, err := g.Waiting(ctx, "bob", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Unit != "todo" || list[0].Number != n {
		t.Errorf("bob waits for %+v", list)
	}
	// alice's own waits for her too.
	if list, _ := g.Waiting(ctx, "alice", 10); len(list) != 1 || !list[0].Mine {
		t.Errorf("alice waits for %+v", list)
	}
	// Approved by bob, it no longer waits for him; merged, its branch goes.
	if err := g.Approve(ctx, "bob", "todo", "config", n); err != nil {
		t.Fatal(err)
	}
	if list, _ := g.Waiting(ctx, "bob", 10); len(list) != 0 {
		t.Errorf("bob still waits for %+v", list)
	}
	if err := g.Merge(ctx, "alice", "todo", "config", n); err != nil {
		t.Fatal(err)
	}
	if got := env.Get("todo", "config", ch.Number); got.State != gitserver.Merged {
		t.Errorf("not merged: %+v", got)
	}
	if bs, _ := env.Git.Branches(ctx, "todo", "config"); slices.ContainsFunc(bs, func(b gitserver.BranchOut) bool { return b.Name == "change/alice-1" }) {
		t.Error("its branch stayed")
	}
}

func TestAChangeOpenedLinksItsCard(t *testing.T) {
	c := Change{Unit: "todo", Repo: "config", Number: 4, URL: "https://git.garrison.example.com/todo/config/changes/4"}
	if got := (&Tools{Dashboard: "https://example.com"}).links(c); !strings.HasSuffix(got, "\nReview it: https://example.com/c/todo/config/4") {
		t.Errorf("with a dashboard: %q", got)
	}
	if got := (&Tools{}).links(c); !strings.HasSuffix(got, "\nReview it: https://git.garrison.example.com/todo/config/changes/4") {
		t.Errorf("without: %q", got)
	}
}
