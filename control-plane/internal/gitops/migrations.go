package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// migration is a unit's migration as the deployer found it on main.
type migration struct {
	name, rel, commit string
	m                 *stack.Migration
}

// pendingMigrations are the migrations of a unit's config, migrations/
// *.yaml, not yet run at the commit that last changed them. The stacks
// they apply wait for them (held), as on their own the deployer may refuse
// them: their data would be on two machines until the moves before them ran.
// Files that cannot be read are reported in errs and hold nothing.
func (c *Config) pendingMigrations(ctx context.Context, ns, cfgDir string) (pending []migration, held map[string]bool, errs []error) {
	held = map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(cfgDir, stack.MigrationDir, "*.yaml"))
	for _, file := range files {
		rel := stack.MigrationDir + "/" + filepath.Base(file)
		at := fmt.Sprintf("%s/config/%s", ns, rel)
		data, err := os.ReadFile(file)
		var m *stack.Migration
		if err == nil {
			m, err = stack.ParseMigration(data)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", at, err))
			continue
		}
		id, err := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", rel)
		if err != nil || id == "" {
			errs = append(errs, fmt.Errorf("%s: its commit: %v", at, err))
			continue
		}
		name := strings.TrimSuffix(filepath.Base(file), ".yaml")
		if c.migrated[ns+"/"+name+"@"+id] {
			continue
		}
		pending = append(pending, migration{name: name, rel: rel, commit: id, m: m})
		for _, a := range m.Applies() {
			stackName, env, _ := strings.Cut(a, "/")
			held[appKey(ns, stackName, env)] = true
		}
	}
	return pending, held, errs
}

// migrate runs the pending migrations' steps in order, each migration
// once per commit, stopping at the first step that fails; the feed records
// each. A move takes the environment's own data, without the shares its
// new stack mounts, and leaves it stopped; the apply after it starts it.
// held holds what the loop of stacks would have deployed of each held
// environment: deployed counts it once its apply step ran.
func (c *Config) migrate(ctx context.Context, ns, cfgDir string, pending []migration, stacks map[string]*stack.Stack, deployed, held map[string]App) []error {
	var errs []error
	for _, mg := range pending {
		if c.migrated == nil {
			c.migrated = map[string]bool{}
		}
		c.migrated[ns+"/"+mg.name+"@"+mg.commit] = true
		at := fmt.Sprintf("%s/config/%s", ns, mg.rel)
		ev := events.Event{Kind: events.KindMigration, Status: events.StatusRunning, Unit: ns, Commit: mg.commit,
			Title: fmt.Sprintf("migration %s: %d steps", mg.rel, len(mg.m.Steps)), Key: "migration:" + ns + "/" + mg.name + "@" + mg.commit}
		c.record(ctx, ev)
		var done []string
		fail := func(i int, err error) {
			errs = append(errs, fmt.Errorf("%s: step %d: %w", at, i+1, err))
			ev.Status, ev.Detail = events.StatusFailed, strings.Join(append(done, fmt.Sprintf("step %d failed: %v", i+1, err)), "\n")
			ev.Title = fmt.Sprintf("migration %s stopped at step %d of %d", mg.rel, i+1, len(mg.m.Steps))
		}
		started := time.Now()
		ok := true
		for i, st := range mg.m.Steps {
			if st.Move != nil {
				what, err := c.migrationMove(ctx, ns, cfgDir, st.Move, stacks, deployed)
				if err != nil {
					fail(i, err)
					ok = false
					break
				}
				done = append(done, fmt.Sprintf("step %d: %s", i+1, what))
				continue
			}
			s, found := stacks[st.Apply.Stack]
			if !found {
				fail(i, fmt.Errorf("there is no stack %s that could be read", st.Apply.Stack))
				ok = false
				break
			}
			key := appKey(ns, st.Apply.Stack, st.Apply.Environment)
			app, found := held[key]
			if !found {
				fail(i, fmt.Errorf("%s has no environment %s to deploy", st.Apply.Stack, st.Apply.Environment))
				ok = false
				break
			}
			o, err := c.options(ctx, s, st.Apply.Environment, app.Commit, app.Commits, cfgDir)
			if err == nil {
				err = apply.Stack(ctx, c.Run, s, o)
			}
			if err != nil {
				fail(i, err)
				ok = false
				break
			}
			deployed[key] = app
			done = append(done, fmt.Sprintf("step %d: deployed %s", i+1, key))
		}
		if ok {
			ev.Status, ev.Detail = events.StatusOK, strings.Join(done, "\n")
			ev.Title = fmt.Sprintf("migration %s done: %d steps in %s", mg.rel, len(mg.m.Steps), time.Since(started).Round(time.Second))
		}
		c.record(ctx, ev)
	}
	return errs
}

// migrationMove is a migration's move: the environment's own data to m.To,
// as a moves/ request moves it, but without the shares its stack (as on
// main) mounts. On a failure before its volumes pointed there, it starts
// again where it was, without them.
func (c *Config) migrationMove(ctx context.Context, ns, cfgDir string, m *stack.Move, stacks map[string]*stack.Stack, deployed map[string]App) (string, error) {
	s, ok := stacks[m.Stack]
	if !ok {
		return "", fmt.Errorf("there is no stack %s that could be read", m.Stack)
	}
	app, ok := deployed[appKey(ns, m.Stack, m.Environment)]
	if !ok {
		return "", fmt.Errorf("%s is not deployed in %s", m.Stack, m.Environment)
	}
	node, err := apply.EnvNode(ctx, c.Run, app.Stack)
	if err != nil {
		return "", err
	}
	if node == m.To {
		return fmt.Sprintf("%s is on %s already", app.Stack, m.To), nil
	}
	if node == "" {
		return "", fmt.Errorf("%s has no data to move", app.Stack)
	}
	alone := stack.WithoutShares(s)
	pipe := c.Pipe
	if pipe == nil {
		pipe = apply.NodePipe(c.Run)
	}
	started := time.Now()
	moved, err := apply.MoveEnv(ctx, c.Run, pipe, "", alone, m.Environment, m.To, apply.SnapshotStamp(started))
	c.snapsChanged = true
	if err != nil {
		if !moved {
			if o, oerr := c.options(ctx, alone, m.Environment, app.Commit, app.Commits, cfgDir); oerr == nil {
				apply.Stack(ctx, c.Run, alone, o)
			}
		}
		return "", err
	}
	return fmt.Sprintf("moved %s with its data from %s to %s in %s", app.Stack, node, m.To, time.Since(started).Round(time.Second)), nil
}
