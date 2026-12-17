package gateway

import (
	"context"
	"testing"
)

// Proposals of an app's repo are brought up to date with main, as their
// authors; one that conflicts in code is said so once; a config's change
// that merges cleanly is left as it is, and so is a branch not a proposal.
func TestProposalsAreKeptCurrent(t *testing.T) {
	env, g := newGit(t)
	env.Unit("homepage", []string{"bob"}, []string{"carol"})
	env.Repo("homepage", "todo", map[string]string{"main.go": "v1\n", "page.html": "p1\n"})
	env.Repo("homepage", "config", map[string]string{"routines.yaml": "[]\n", "members.yaml": "admins: [bob]\n"})
	one := env.Change("bob", "homepage", "todo", "change/bob-1", "Main", "", map[string]string{"main.go": "bob\n"})
	two := env.Change("carol", "homepage", "todo", "agent/dev/carol-2", "Page", "", map[string]string{"page.html": "carol\n"})
	four := env.Change("bob", "homepage", "todo", "feature", "Feature", "", map[string]string{"feature.md": "f\n"})
	nine := env.Change("bob", "homepage", "config", "change/bob-9", "Routines", "", map[string]string{"routines.yaml": "- name: daily\n"})
	env.Write("homepage", "todo", "main", "Moved on", map[string]string{"page.html": "main\n", "x.md": "x\n"})
	env.Write("homepage", "config", "main", "Moved on", map[string]string{"members.yaml": "admins: [bob, carol]\n"})
	three := env.Change("bob", "homepage", "todo", "change/bob-3", "Current", "", map[string]string{"three.md": "3\n"})

	m := &Members{Gitea: g}
	for range 2 { // the second time, nothing new happens
		if err := m.keepCurrent(context.Background(), "homepage"); err != nil {
			t.Fatal(err)
		}
	}
	if env.Read("homepage", "todo", "x.md", "change/bob-1") != "x\n" || env.Read("homepage", "todo", "main.go", "change/bob-1") != "bob\n" {
		t.Error("#1 was not brought up to date")
	}
	if ch := env.Get("homepage", "todo", one.Number); len(ch.Comments) != 0 {
		t.Errorf("#1 has comments: %+v", ch.Comments)
	}
	if ch := env.Get("homepage", "todo", two.Number); ch.HeadSHA != two.HeadSHA || len(ch.Comments) != 1 {
		t.Errorf("#2: head %s, %d comments", ch.HeadSHA, len(ch.Comments))
	}
	for _, c := range []struct {
		repo string
		n    int64
		sha  string
	}{{"todo", three.Number, three.HeadSHA}, {"todo", four.Number, four.HeadSHA}, {"config", nine.Number, nine.HeadSHA}} {
		if ch := env.Get("homepage", c.repo, c.n); ch.HeadSHA != c.sha || len(ch.Comments) != 0 {
			t.Errorf("%s#%d was touched", c.repo, c.n)
		}
	}
}
