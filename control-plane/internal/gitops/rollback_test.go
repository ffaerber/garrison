package gitops

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

type feed struct{ events []events.Event }

func (f *feed) Record(_ context.Context, e events.Event) { f.events = append(f.events, e) }

// rollout sets up grafana at g1, running, with a new commit g2 that runs
// only if sick is false; its updates merge as merge says.
func rollout(t *testing.T, merge string, sick *bool) (*Config, *fakeGit, *feed) {
	t.Helper()
	c, f := setup(t)
	seen := &feed{}
	c.Events = seen
	c.Run = func(ctx context.Context, env []string, in []byte, name string, args ...string) ([]byte, error) {
		out, err := f.run(ctx, env, in, name, args...)
		if name == "kubectl" && args[0] == "get" && stackOf(args) != "" {
			return []byte("deployment.apps/" + stackOf(args) + "\n"), nil
		}
		if name == "kubectl" && args[0] == "rollout" && args[2] == "deployment.apps/grafana" && *sick {
			return nil, errors.New("timed out waiting for the condition")
		}
		return out, err
	}
	settles, gives := RolloutSettles, RolloutGivesUp
	t.Cleanup(func() { RolloutSettles, RolloutGivesUp = settles, gives })
	f.repos["grafana"][".garrison/upkeep.yaml"] = "updates: {merge: " + merge + "}\n"
	if _, err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.commit["grafana"] = "g2"
	f.calls = nil
	return c, f, seen
}

func wentBack(f *fakeGit) bool {
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasSuffix(c, "reset -q --hard g1") })
}

func syncs(t *testing.T, c *Config, n int, force bool) State {
	t.Helper()
	var s State
	for range n {
		var err error
		if s, err = c.Sync(context.Background(), force); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// A stack that updates itself goes back to its last good commit when the
// new one does not run, and stays there until its main moves on.
func TestABadUpdateGoesBack(t *testing.T) {
	sick := true
	c, f, seen := rollout(t, "auto", &sick)
	// Within its time it is only watched.
	if s := syncs(t, c, 2, false); s.Watch["grafana"].Good != "g1" || s.Stacks["grafana"] != "g2" || wentBack(f) {
		t.Fatalf("watched: %+v", s)
	}
	RolloutGivesUp = 0
	s := syncs(t, c, 1, false)
	if !wentBack(f) || s.Stacks["grafana"] != "g1" || s.Held["grafana"] != (Held{Bad: "g2", Good: "g1"}) || len(s.Watch) != 0 {
		t.Fatalf("went back: %v, %+v", wentBack(f), s)
	}
	last := seen.events[len(seen.events)-1]
	if last.Status != events.StatusFailed || last.Commit != "g2" || !strings.Contains(last.Title, "went back") {
		t.Errorf("the feed: %+v", last)
	}
	// It stays: nothing is deployed again, and everything deployed again
	// (a restart) deploys the good commit.
	n := len(seen.events)
	f.calls = nil
	syncs(t, c, 2, false)
	if len(f.deploys()) != 0 {
		t.Errorf("held, yet deployed: %v", f.deploys())
	}
	if s = syncs(t, c, 1, true); !wentBack(f) || s.Stacks["grafana"] != "g1" || s.Held["grafana"].Bad != "g2" {
		t.Errorf("after a restart: %+v", s)
	}
	for _, e := range seen.events[n:] {
		if e.Status == events.StatusFailed {
			t.Errorf("told again: %+v", e)
		}
	}
	// Main moves on: deployed as any commit, and known good to go back to.
	sick = false
	f.commit["grafana"] = "g3"
	if s = syncs(t, c, 1, false); s.Stacks["grafana"] != "g3" || len(s.Held) != 0 || s.Watch["grafana"].Good != "g1" {
		t.Errorf("moved on: %+v", s)
	}
}

// An update that runs is settled; a break starts its time anew.
func TestAGoodUpdateSettles(t *testing.T) {
	sick := false
	c, _, seen := rollout(t, "auto", &sick)
	RolloutSettles = time.Hour
	if s := syncs(t, c, 2, false); s.Watch["grafana"].Runs.IsZero() {
		t.Fatalf("runs, not yet settled: %+v", s)
	}
	sick = true
	if s := syncs(t, c, 1, false); !s.Watch["grafana"].Runs.IsZero() {
		t.Fatalf("broken off: %+v", s)
	}
	sick, RolloutSettles = false, 0
	if s := syncs(t, c, 1, false); len(s.Watch) != 0 || s.Stacks["grafana"] != "g2" {
		t.Errorf("settled: %+v", s)
	}
	for _, e := range seen.events {
		if e.Status == events.StatusFailed {
			t.Errorf("told as failed: %+v", e)
		}
	}
}

// A stack whose updates a person merges stays at the new commit, and the
// feed says so once.
func TestAReviewedUpdateStays(t *testing.T) {
	sick := true
	c, f, seen := rollout(t, "review", &sick)
	syncs(t, c, 1, false)
	RolloutGivesUp = 0
	s := syncs(t, c, 3, false)
	failed := 0
	for _, e := range seen.events {
		if e.Status == events.StatusFailed {
			failed++
		}
	}
	if wentBack(f) || s.Stacks["grafana"] != "g2" || len(s.Held) != 0 || failed != 1 {
		t.Errorf("went back %v, told %d times, %+v", wentBack(f), failed, s)
	}
}

// Two commits in a row that do not run: the way back leads past both.
func TestGoingBackPastAnUnsettledCommit(t *testing.T) {
	now := time.Now()
	prev := State{Stacks: map[string]string{"grafana": "g2", LastStack: "c1"}, Watch: map[string]Watch{"grafana": {Commit: "g2", Good: "g1"}}}
	if w, ok := watchFor(prev, "grafana", "g3", now); !ok || w.Good != "g1" || w.Commit != "g3" {
		t.Errorf("%v %+v", ok, w)
	}
	if _, ok := watchFor(prev, LastStack, "c2", now); ok {
		t.Error("the deployer watches itself")
	}
	if _, ok := watchFor(prev, "loki", "l1", now); ok {
		t.Error("a first commit has nothing to go back to")
	}
}
