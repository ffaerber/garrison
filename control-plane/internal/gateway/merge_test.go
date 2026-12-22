package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
)

// The first releases of a repo that had none.
func TestTheFirstReleasesAreAllTold(t *testing.T) {
	env, g := newGit(t)
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "app", map[string]string{"a": "1"})
	ctx := context.Background()
	for _, tag := range []string{"v1", "v2"} {
		env.Write("todo", "app", "main", tag, map[string]string{"a": tag})
		if err := env.Git.MakeRelease(ctx, "todo", "app", tag, "main", tag); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond)
	}
	rels, err := g.ReleasesSince(ctx, "todo", "app", "", 10)
	if err != nil || len(rels) != 2 {
		t.Errorf("since none: %d releases, want 2 (%v)", len(rels), err)
	}
}

// Where the agents decide, nobody looks at a change: its build is what
// stands between it and main.
func TestAFailedBuildIsNotMergedByAnAgent(t *testing.T) {
	env, tools := grantsGit(t)
	ctx := context.Background()
	helper := &agents.Agent{Unit: "homepage", Name: "helper", Tools: []string{"propose_patch", "merge_change"}}
	bob := Person{Name: "bob", StartedBy: "person"}
	env.Write("homepage", "config", "main", "Agents decide", map[string]string{agents.AutonomyFile: agents.AutonomyText(agents.DecideAgents)})
	env.Write("homepage", "todo", "main", "Build", map[string]string{".garrison/build.yaml": "on:\n  push:\n    branches: [\"**\"]\nsteps:\n  - name: test\n    image: alpine:3.25\n    run: echo test\n"})
	raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "patch": aPatch(), "title": "T", "base": "main"})
	if _, err := tools.Call(ctx, bob, helper, "propose_patch", raw); err != nil {
		t.Fatal(err)
	}
	ch := newest(env)
	merge, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "number": ch.Number})
	for _, state := range []string{"", gitserver.Pending, gitserver.Failure} {
		if state != "" {
			if err := env.Git.SetCheck(ctx, "homepage", "todo", ch.HeadSHA, gitserver.CheckIn{Context: gitserver.BuildContext, State: state}); err != nil {
				t.Fatal(err)
			}
		}
		_, err := tools.Call(ctx, bob, helper, "merge_change", merge)
		if err == nil {
			t.Fatalf("merged with its build %q", state)
		}
		// Waited for only while it may still pass (agentapi's mergeWhenGreen).
		if waits := strings.Contains(err.Error(), ChecksRun); waits != (state != gitserver.Failure) {
			t.Errorf("build %q: waits %v: %v", state, waits, err)
		}
	}
	env.Git.SetCheck(ctx, "homepage", "todo", ch.HeadSHA, gitserver.CheckIn{Context: gitserver.BuildContext, State: gitserver.Success})
	if _, err := tools.Call(ctx, bob, helper, "merge_change", merge); err != nil {
		t.Errorf("with its build green: %v", err)
	}
}
