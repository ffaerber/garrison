package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver/gittest"
)

// newGit is a test's Git server and the gateway's way to it.
func newGit(t *testing.T) (*gittest.Env, *Git) {
	t.Helper()
	env := gittest.New(t)
	return env, &Git{Git: env.Git, User: gittest.Platform}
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

// Opening an app to people without an account waits for a person where the
// agents decide, and no agent merges it, whatever its grants; closing one,
// or changing one that is open, does not wait.
func TestOpeningAnAppWaitsForAPerson(t *testing.T) {
	env, g := newGit(t)
	app := func(tag, envs string) string {
		return "entrypoint: web\nservices:\n  web: { image: \"traefik/whoami:" + tag + "\", port: 80 }\nenvironments:\n  main: { " + envs + " }\n"
	}
	env.Repo("lab", "config", map[string]string{agents.AutonomyFile: agents.AutonomyText(agents.DecideAgents),
		"stacks/closed.yaml": app("v1.11", "private: true"), "stacks/open.yaml": app("v1.11", "")})
	ctx := context.Background()
	tools := &Tools{Git: g}
	dev := &agents.Agent{Unit: "lab", Name: "dev", Tools: []string{"merge_change"}, Grants: []agents.Grant{
		{Repo: "config", Branch: "main", Level: agents.LevelAutonomous, For: agents.ForEveryone}}}
	for i, c := range []struct {
		what, file, text string
		free             bool
	}{
		{"a new open app", "stacks/new.yaml", app("v1.11", ""), false},
		{"opened to everyone", "stacks/closed.yaml", app("v1.11", ""), false},
		{"opened to sign-ups", "stacks/closed.yaml", app("v1.11", "signin: public"), false},
		{"closed", "stacks/open.yaml", app("v1.11", "private: true"), true},
		{"a new version of an open app", "stacks/open.yaml", app("v1.12.0", ""), true},
	} {
		ch := env.Change("", "lab", "config", "change/"+string(rune('a'+i)), "Change", "", map[string]string{c.file: c.text})
		if ok, why, err := g.agentsDecide(ctx, "lab", int(ch.Number), ch.HeadSHA); err != nil || ok != c.free {
			t.Errorf("%s: %v %q %v", c.what, ok, why, err)
		}
		if c.free {
			continue
		}
		_, err := tools.mergeChange(ctx, Person{Name: gittest.Platform, StartedBy: "person"}, dev, "lab", "config", int(ch.Number))
		var r refused
		if !errors.As(err, &r) || !strings.Contains(err.Error(), "A person always confirms that") {
			t.Errorf("%s, merged by an agent: %v", c.what, err)
		}
	}
}
