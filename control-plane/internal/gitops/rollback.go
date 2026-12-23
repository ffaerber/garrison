package gitops

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/system"
)

// A system stack's new commit is watched after its deploy, without holding
// up the rest: each sync looks whether all of it runs. Once it has for
// RolloutSettles, the commit is good. If it has not within RolloutGivesUp,
// the feed says so, and a stack whose updates merge by themselves goes back
// to its last good commit, where it stays until its main moves on: nobody
// looked at that update, so nobody may be there to mend it. A stack whose
// updates a person merges stays as it is: a way back over a migration
// (Keycloak's or Postgres's) does more harm than waiting for them.

var (
	// RolloutSettles is how long a new commit must run without a break.
	RolloutSettles = 2 * time.Minute
	// RolloutGivesUp is how long it may take until it does.
	RolloutGivesUp = 10 * time.Minute
)

// Watch is a stack's new commit whose rollout is not settled yet.
type Watch struct {
	Commit string    `json:"commit"`
	Good   string    `json:"good"` // the last commit that ran
	Since  time.Time `json:"since"`
	// Runs is since when all of it runs; zero while it does not.
	Runs time.Time `json:"runs,omitzero"`
}

// Held is a stack that went back: main is at Bad, Good is deployed.
type Held struct {
	Bad  string `json:"bad"`
	Good string `json:"good"`
}

// watchFor is the watch of name now at commit, after prev: what it goes
// back to is the last commit known to run, not one that never settled.
// None for a stack's first commit, and none for the deployer's own.
func watchFor(prev State, name, commit string, now time.Time) (Watch, bool) {
	good := prev.Stacks[name]
	if w, ok := prev.Watch[name]; ok {
		if w.Commit == commit {
			return w, true // deployed again: it is watched as before
		}
		good = w.Good
	}
	if good == "" || good == commit || name == LastStack {
		return Watch{}, false
	}
	return Watch{Commit: commit, Good: good, Since: now}, true
}

// look looks once whether name's watched commit runs. It returns the watch
// to go on with, or none (nil) when it is settled, one way or the other,
// and held when the stack went back.
func (c *Config) look(ctx context.Context, name, dir string, w Watch, now time.Time) (*Watch, *Held, error) {
	err := system.Wait(ctx, c.Run, name, "1s")
	switch {
	case err == nil && w.Runs.IsZero():
		w.Runs = now
		fallthrough
	case err == nil:
		if now.Sub(w.Runs) < RolloutSettles {
			return &w, nil, nil
		}
		log.Printf("%s runs at %.12s", name, w.Commit)
		return nil, nil, nil
	}
	w.Runs = time.Time{}
	if now.Sub(w.Since) < RolloutGivesUp {
		return &w, nil, nil
	}
	ev := events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Repo: name, Commit: w.Commit,
		Key: "deploy-failed:" + c.Org + "/" + name + "@" + w.Commit}
	if !updatesItself(dir) {
		ev.Title = fmt.Sprintf("the system stack %s does not run at its new commit", name)
		ev.Detail = fmt.Sprintf("Not all of it runs %s after the deploy: %v\n\nIt stays so until its main changes: the commit that ran before is %s.", RolloutGivesUp, err, w.Good)
		c.record(ctx, ev)
		return nil, nil, nil
	}
	if derr := c.deployAt(ctx, name, dir, w.Good); derr != nil {
		// Tried again at the next sync.
		return &w, nil, fmt.Errorf("%s: going back to %.12s: %w", name, w.Good, derr)
	}
	log.Printf("%s went back from %.12s to %.12s: %v", name, w.Commit, w.Good, err)
	ev.Title = fmt.Sprintf("the system stack %s went back to the version before: its update does not run", name)
	ev.Detail = fmt.Sprintf("Not all of it runs %s after the deploy: %v\n\nThe commit %s is deployed again, and stays until main changes; main still names the version that failed.", RolloutGivesUp, err, w.Good)
	c.record(ctx, ev)
	return nil, &Held{Bad: w.Commit, Good: w.Good}, nil
}

// deployAt deploys name as it was at commit. Its checkout stays there until
// the next sync fetches main again.
func (c *Config) deployAt(ctx context.Context, name, dir, commit string) error {
	if _, err := c.git(ctx, "-C", dir, "reset", "-q", "--hard", commit); err != nil {
		return err
	}
	return system.Deploy(ctx, c.Run, system.Stack{Name: name, Dir: dir}, c.Env)
}

// updatesItself tells whether the stack in dir lets its updates merge by
// themselves (updates: merge: auto in its upkeep.yaml).
func updatesItself(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, agents.RepoUpkeepFile))
	if err != nil {
		return false
	}
	u, why := agents.ParseUpkeep(raw)
	return len(why) == 0 && u.Updates != nil && u.Updates.Merge == agents.MergeAuto
}
