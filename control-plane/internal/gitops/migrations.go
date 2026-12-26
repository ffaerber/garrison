package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/durable"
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
			if st.Run != nil {
				what, err := c.migrationRun(ctx, ns, cfgDir, mg, i, st.Run, stacks, deployed)
				if err != nil {
					fail(i, err)
					ok = false
					break
				}
				done = append(done, fmt.Sprintf("step %d: %s", i+1, what))
				continue
			}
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

// migrationRun is a migration's run step: once ever, in the environment as
// deployed, after a snapshot of its data, which restores what it changed;
// WorkDir/ran.json remembers the steps that succeeded, also across
// restarts, which run a migration again (moves and applies find their work
// done). One that failed runs again when its migration changes.
func (c *Config) migrationRun(ctx context.Context, ns, cfgDir string, mg migration, i int, r *stack.Run, stacks map[string]*stack.Stack, deployed map[string]App) (string, error) {
	id := fmt.Sprintf("%s/%s@%s#%d", ns, mg.name, mg.commit, i+1)
	ran, err := c.ranSteps()
	if err != nil {
		return "", err
	}
	if at, ok := ran[id]; ok {
		return fmt.Sprintf("ran %s already, at %s", r.Command[0], at), nil
	}
	s, ok := stacks[r.Stack]
	if !ok {
		return "", fmt.Errorf("there is no stack %s that could be read", r.Stack)
	}
	if err := s.CheckJob(r.Job); err != nil {
		return "", err
	}
	app, ok := deployed[appKey(ns, r.Stack, r.Environment)]
	if !ok {
		return "", fmt.Errorf("%s is not deployed in %s", r.Stack, r.Environment)
	}
	o, err := c.options(ctx, s, r.Environment, app.Commit, app.Commits, cfgDir)
	if err != nil {
		return "", err
	}
	started := time.Now()
	snap := apply.DeploySnapshot + apply.SnapshotStamp(started) + "-" + mg.commit[:min(7, len(mg.commit))]
	took, err := apply.SnapshotEnv(ctx, c.Run, "", s, r.Environment, snap)
	if err != nil {
		return "", fmt.Errorf("no snapshot before it, so not run: %w", err)
	}
	c.snapsChanged = c.snapsChanged || took
	sum := sha256.Sum256([]byte(ns + "/" + mg.name))
	name := fmt.Sprintf("run-%s-%d", hex.EncodeToString(sum[:4]), i+1)
	log, err := apply.RunJob(ctx, c.Run, s, o, name, r.Job, 1)
	c.recordJob(ctx, ns, "", mg.commit, app.Stack, apply.JobRun{Name: mg.rel + " step " + fmt.Sprint(i+1), When: "once, after a snapshot,", Took: time.Since(started), Log: log, Err: err})
	if err != nil {
		return "", fmt.Errorf("%v; its data before it is the snapshot %s", err, snap)
	}
	ran[id] = time.Now().UTC().Format(time.RFC3339)
	if err := c.writeRan(ran); err != nil {
		return "", fmt.Errorf("it ran, but could not be noted: %w", err)
	}
	what := fmt.Sprintf("ran %s in %s, after the snapshot %s", strings.Join(r.Command, " "), app.Stack, snap)
	if !took {
		what = fmt.Sprintf("ran %s in %s (no data to snapshot)", strings.Join(r.Command, " "), app.Stack)
	}
	return what, nil
}

// ranSteps are the migrations' run steps that succeeded, by
// <unit>/<migration>@<commit>#<step>, with when: WorkDir/ran.json.
func (c *Config) ranSteps() (map[string]string, error) {
	ran := map[string]string{}
	data, err := os.ReadFile(filepath.Join(c.WorkDir, "ran.json"))
	if errors.Is(err, os.ErrNotExist) {
		return ran, nil
	}
	if err != nil {
		return nil, err
	}
	// A broken one is not begun anew: steps that ran would run again.
	if err := json.Unmarshal(data, &ran); err != nil {
		return nil, fmt.Errorf("which migrations ran cannot be read (%s): %w", filepath.Join(c.WorkDir, "ran.json"), err)
	}
	return ran, nil
}

func (c *Config) writeRan(ran map[string]string) error {
	data, err := json.MarshalIndent(ran, "", "  ")
	if err != nil {
		return err
	}
	return durable.Write(filepath.Join(c.WorkDir, "ran.json"), append(data, '\n'), 0o644)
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
