package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// SnapshotsEvery is how often the deployer lists the snapshots again when it
// took none itself: Sanoid takes them on its own schedule.
const SnapshotsEvery = 5 * time.Minute

// EnvSnapshots are the snapshots of one environment's datasets, kept in
// WorkDir/snapshots.json by its Swarm stack name (the hostname) for the
// gateway.
type EnvSnapshots struct {
	Unit      string       `json:"unit"`
	Snapshots []apply.Snap `json:"snapshots"` // oldest first
}

// ReadSnapshots reads what the deployer last listed.
func ReadSnapshots(workDir string) (map[string]EnvSnapshots, time.Time, error) {
	file := filepath.Join(workDir, "snapshots.json")
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]EnvSnapshots{}, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	var out map[string]EnvSnapshots
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, time.Time{}, err
	}
	st, _ := os.Stat(file)
	return out, st.ModTime(), nil
}

// listSnapshots writes snapshots.json when the deployer changed snapshots,
// and otherwise every SnapshotsEvery.
func (c *Config) listSnapshots(ctx context.Context) error {
	if !c.snapsChanged && time.Since(c.snapsListed) < SnapshotsEvery {
		return nil
	}
	root := strings.TrimPrefix(render.DefaultDataRoot, "/")
	// Every machine's: an environment's data is on one of them.
	nodes, err := apply.Nodes(ctx, c.Run)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		nodes = []string{""} // the main machine, before the zfs pods run
	}
	out := map[string]EnvSnapshots{}
	for _, n := range nodes {
		on := apply.WithNode(ctx, n)
		// Every pool of the machine with Garrison's data: an environment
		// with data in several has the same snapshots in each, listed once.
		pools, err := apply.PoolsOn(on, c.Run)
		if err != nil || len(pools) == 0 {
			pools = []string{apply.DefaultPool}
		}
		for _, p := range pools {
			r := strings.TrimPrefix(apply.PoolRoot(p), "/")
			if p == apply.DefaultPool {
				r = root
			}
			if _, err := c.Run(on, nil, nil, "zfs", "list", "-H", "-o", "name", r); err != nil {
				continue // no app has data there yet
			}
			// <root>/<unit>/stacks/<label> are three below root; their
			// snapshots one more.
			m, err := apply.ListSnapshots(on, c.Run, r, 4)
			if err != nil {
				return err
			}
			for ds, snaps := range m {
				parts := strings.Split(strings.TrimPrefix(ds, r+"/"), "/")
				if len(parts) != 3 || parts[1] != "stacks" {
					continue
				}
				// By the environment's stack name, <label>.<unit>, as
				// list_stacks names it; its datasets' folder is its label.
				key := parts[2] + "." + parts[0]
				e := out[key]
				e.Unit = parts[0]
				for _, sn := range snaps {
					if !slices.ContainsFunc(e.Snapshots, func(x apply.Snap) bool { return x.Name == sn.Name }) {
						e.Snapshots = append(e.Snapshots, sn)
					}
				}
				slices.SortFunc(e.Snapshots, func(a, b apply.Snap) int { return a.Created.Compare(b.Created) })
				out[key] = e
			}
		}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(c.WorkDir, "snapshots.json")
	if err := os.WriteFile(file+".tmp", append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(file+".tmp", file); err != nil {
		return err
	}
	c.snapsChanged, c.snapsListed = false, time.Now()
	return nil
}

// restoreEnv is apply.RestoreEnv; tests put a failing one in its place.
var restoreEnv = apply.RestoreEnv

// restores carries out the restore requests of a unit's config,
// restores/*.yaml, each once: the commit that last changed the file is
// recorded on the environment's dataset. Of several for one environment,
// only the newest counts: the mark holds one, and an older request, done
// or not, would look new again once a newer one was done, and be carried
// out over what was written since. The environment is deployed again
// afterwards, at the commit it runs, unless its data were left of mixed
// times; a start that fails is tried again by the syncs after.
func (c *Config) restores(ctx context.Context, ns, cfgDir string, stacks map[string]*stack.Stack, deployed map[string]App) []error {
	files, _ := filepath.Glob(filepath.Join(cfgDir, stack.RestoreDir, "*.yaml"))
	var errs []error
	// The requests' commits, newest first, and the newest per environment.
	order := map[string]int{}
	if hist, err := c.git(ctx, "-C", cfgDir, "log", "--format=%H", "--", stack.RestoreDir); err == nil {
		for i, h := range strings.Fields(hist) {
			if _, ok := order[h]; !ok {
				order[h] = i
			}
		}
	}
	newest := map[string]string{} // stack@environment: its file
	newestAt := map[string]int{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		r, err := stack.ParseRestore(data)
		if err != nil {
			continue
		}
		rel := stack.RestoreDir + "/" + filepath.Base(file)
		id, err := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", rel)
		at, ok := order[id]
		if err != nil || !ok {
			continue
		}
		k := r.Stack + "@" + r.Environment
		if cur, seen := newestAt[k]; !seen || at < cur || at == cur && file > newest[k] {
			newest[k], newestAt[k] = file, at
		}
	}
	for _, file := range files {
		rel := stack.RestoreDir + "/" + filepath.Base(file)
		at := fmt.Sprintf("%s/config/%s", ns, rel)
		data, err := os.ReadFile(file)
		var r *stack.Restore
		if err == nil {
			r, err = stack.ParseRestore(data)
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
		if f, ok := newest[r.Stack+"@"+r.Environment]; ok && f != file {
			continue // a newer request for the same environment counts
		}
		s, ok := stacks[r.Stack]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: there is no stack %s that could be read", at, r.Stack))
			continue
		}
		app, ok := deployed[appKey(ns, r.Stack, r.Environment)]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: %s is not deployed in %s", at, r.Stack, r.Environment))
			continue
		}
		done, err := apply.Restored(ctx, c.Run, "", s, r.Environment)
		if err != nil {
			// Not knowing is not "not done": it is asked again next sync.
			log.Printf("apps: %s: cannot tell yet whether it was restored: %v", at, err)
			continue
		}
		if done == id {
			continue // done before
		}
		// A request that failed is not tried again until the deployer
		// restarts: it would stop the app on every sync.
		if c.restoreTried == nil {
			c.restoreTried = map[string]bool{}
		}
		if c.restoreTried[app.Stack+"@"+id] {
			continue
		}
		c.restoreTried[app.Stack+"@"+id] = true
		log.Printf("apps: restoring %s to %s, as %s asks", app.Stack, r.Snapshot, at)
		restore := events.Event{Kind: events.KindRestore, Status: events.StatusRunning, Unit: ns, Commit: id,
			Title: fmt.Sprintf("restoring %s to the snapshot %s, as %s asks", app.Stack, r.Snapshot, rel), Key: "restore:" + app.Stack + "@" + id}
		c.record(ctx, restore)
		err = restoreEnv(ctx, c.Run, "", s, r.Environment, r.Snapshot, apply.SnapshotStamp(time.Now()), id)
		c.snapsChanged = true
		var mixed *apply.MixedError
		if errors.As(err, &mixed) {
			// Not started on data of two times: held until a person acts.
			errs = append(errs, fmt.Errorf("%s: %w", at, err))
			restore.Status, restore.Detail = events.StatusFailed, err.Error()
			restore.Title = fmt.Sprintf("%s was not restored to %s and stays stopped: its data could not be put back as they were", app.Stack, r.Snapshot)
			c.record(ctx, restore)
			app.Held = err.Error()
			deployed[appKey(ns, r.Stack, r.Environment)] = app
			continue
		}
		if app.Held != "" && err == nil {
			app.Held = ""
			deployed[appKey(ns, r.Stack, r.Environment)] = app
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: not restored: %w", at, err))
			restore.Status, restore.Detail = events.StatusFailed, err.Error()
			restore.Title = fmt.Sprintf("%s was not restored to %s", app.Stack, r.Snapshot)
		} else {
			log.Printf("apps: restored %s to %s", app.Stack, r.Snapshot)
			restore.Status, restore.Title = events.StatusOK, fmt.Sprintf("restored %s to the snapshot %s", app.Stack, r.Snapshot)
		}
		c.record(ctx, restore)
		o, err := c.options(ctx, s, r.Environment, app.Commit, app.Commits, cfgDir)
		if err == nil {
			err = apply.Stack(ctx, c.Run, s, o)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s not started again: %w", at, app.Stack, err))
			// Its state says deployed, unchanged: the syncs after would
			// leave it stopped. They deploy it again instead.
			if c.redo == nil {
				c.redo = map[string]bool{}
			}
			c.redo[appKey(ns, r.Stack, r.Environment)] = true
		}
	}
	return errs
}
