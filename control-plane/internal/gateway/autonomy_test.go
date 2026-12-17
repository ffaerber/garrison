package gateway

import (
	"context"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver/gittest"
)

// newGit is a test's Git server and the gateway's way to it.
func newGit(t *testing.T) (*gittest.Env, *Gitea) {
	t.Helper()
	env := gittest.New(t)
	return env, &Gitea{Git: env.Git, User: gittest.Platform}
}

// The approval check, where agents decide: what does not stay with people
// needs no approval; members, the switch and data do; giving the decision
// back to people never needs one. Where people decide, nothing changes.
func TestTheCheckWhereAgentsDecide(t *testing.T) {
	env, g := newGit(t)
	env.Repo("lab", "config", map[string]string{agents.AutonomyFile: agents.AutonomyText(agents.DecideAgents)})
	changes := []map[string]string{
		{"stacks/news.yaml": "x\n"},
		{"members.yaml": "admins: [alice]\n"},
		{agents.AutonomyFile: agents.AutonomyText(agents.DecidePeople)},
		{"restores/r.yaml": "x\n"},
		{agents.AutonomyFile: agents.AutonomyText(agents.DecideAgents) + "# again\n"},
	}
	heads := map[int]string{}
	for i, files := range changes {
		ch := env.Change("", "lab", "config", "change/"+string(rune('a'+i)), "Change", "", files)
		heads[int(ch.Number)] = ch.HeadSHA
	}
	ctx := context.Background()
	for n, want := range map[int]bool{1: true, 2: false, 3: true, 4: false, 5: false} {
		if ok, why, err := g.agentsDecide(ctx, "lab", n, heads[n]); err != nil || ok != want {
			t.Errorf("#%d (%v): %v %q %v", n, changes[n-1], ok, why, err)
		}
	}
	env.Write("lab", "config", "main", "People decide", map[string]string{agents.AutonomyFile: agents.AutonomyText(agents.DecidePeople)})
	if ok, _, err := g.agentsDecide(ctx, "lab", 1, ""); err != nil || ok {
		t.Errorf("people decide, and a stack passed without approval: %v", err)
	}
}
