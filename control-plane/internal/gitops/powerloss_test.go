package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A power loss may leave the deployer's files empty (internal/durable):
// it goes on all the same, deploying everything once more.
func TestAPowerLossEmptiesTheState(t *testing.T) {
	c, f := setup(t)
	seen := &feed{}
	c.Events = seen
	if _, err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.WorkDir, "applied.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.calls, seen.events = nil, nil
	s, err := c.Sync(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Stacks) != 3 || len(f.deploys()) != 3 {
		t.Errorf("deployed %v, state %+v", f.deploys(), s.Stacks)
	}
	if len(seen.events) == 0 || !strings.Contains(seen.events[0].Title, "lost its state") {
		t.Errorf("the feed: %+v", seen.events)
	}
	if s, err = ReadState(c.WorkDir); err != nil || len(s.Stacks) != 3 {
		t.Errorf("afterwards: %+v, %v", s, err)
	}
}

// A checkout git cannot use is made anew; while the Git server is away, the
// one there stays.
func TestABrokenCheckoutIsMadeAnew(t *testing.T) {
	c, f := setup(t)
	if _, err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.WorkDir, "repos", "grafana")
	mark := filepath.Join(dir, "old")
	if err := os.WriteFile(mark, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	away := true
	run := c.Run
	c.Run = func(ctx context.Context, env []string, in []byte, name string, args ...string) ([]byte, error) {
		if name == "git" && slices.Contains(args, "clone") && away {
			return nil, errors.New("connection refused")
		}
		if name == "git" && slices.Contains(args, "reset") && slices.Contains(args, dir) {
			return nil, errors.New("index file smaller than expected")
		}
		return run(ctx, env, in, name, args...)
	}
	if _, err := c.fetch(t.Context(), repo{Name: "grafana", DefaultBranch: "main"}); err == nil || !strings.Contains(err.Error(), "index file") {
		t.Errorf("the reason is %v", err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Error("the checkout went, with nothing in its place")
	}
	away = false
	commit, err := c.fetch(t.Context(), repo{Name: "grafana", DefaultBranch: "main"})
	if err != nil || commit != f.commit["grafana"] {
		t.Errorf("at %q, %v", commit, err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the broken checkout is still there")
	}
	if left, _ := filepath.Glob(filepath.Join(c.WorkDir, "repos", "*.broken")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// What ran is never forgotten: a migration must not run twice.
func TestWhichMigrationsRanIsNotGuessed(t *testing.T) {
	c, _ := setup(t)
	os.MkdirAll(c.WorkDir, 0o755)
	os.WriteFile(filepath.Join(c.WorkDir, "ran.json"), nil, 0o644)
	if _, err := c.ranSteps(); err == nil {
		t.Error("an empty file is taken for no migration run")
	}
}
