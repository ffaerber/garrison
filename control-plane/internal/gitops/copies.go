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
	"sync"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// copiesState is the deployer's file of when each copy last succeeded.
const copiesState = "copies.json"

// copyState is when each copy, "<from>-><to>/<pool>", last succeeded, and
// which run now; a copy runs beside the syncs, which do not wait for it.
type copyState struct {
	mu      sync.Mutex
	last    map[string]time.Time
	running map[string]bool
	loaded  bool
}

// copyMachines starts the copies storage/copies.yaml of garrison's config
// asks for that are due: each machine's data, into another machine's pool,
// every so often (apply.CopyMachine). The feed records each; one that
// fails is tried again at its next turn.
func (c *Config) copyMachines(ctx context.Context, cfgDir string) {
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.CopiesFile))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var cs *stack.Copies
	if err == nil {
		cs, err = stack.ParseCopies(data)
	}
	if err != nil {
		log.Printf("copies: %s/config/%s: %v", c.Org, stack.CopiesFile, err)
		return
	}
	nodes, err := apply.Nodes(ctx, c.Run)
	if err != nil {
		log.Printf("copies: the machines: %v", err)
		return
	}
	st := &c.copies
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded {
		st.last, st.running, st.loaded = map[string]time.Time{}, map[string]bool{}, true
		if b, err := os.ReadFile(filepath.Join(c.WorkDir, copiesState)); err == nil {
			json.Unmarshal(b, &st.last)
		}
	}
	now := time.Now()
	for _, cp := range cs.Copies {
		if !slices.Contains(nodes, cp.To.Machine) {
			log.Printf("copies: there is no machine %s with a pool to copy to", cp.To.Machine)
			continue
		}
		from := cp.From
		if len(from) == 0 {
			for _, n := range nodes {
				if n != cp.To.Machine || cp.To.Pool != "garrison" {
					from = append(from, n)
				}
			}
		}
		for _, f := range from {
			key := fmt.Sprintf("%s->%s/%s", f, cp.To.Machine, cp.To.Pool)
			if st.running[key] || now.Sub(st.last[key]) < cp.Every || !slices.Contains(nodes, f) {
				continue
			}
			st.running[key] = true
			go c.copyOne(ctx, key, f, cp)
		}
	}
}

// copyOne runs one copy, from the machine from, and records it.
func (c *Config) copyOne(ctx context.Context, key, from string, cp stack.Copy) {
	st := &c.copies
	started := time.Now()
	pipe := c.Pipe
	if pipe == nil {
		pipe = apply.NodePipe(c.Run)
	}
	ev := events.Event{Kind: events.KindCopy, Status: events.StatusRunning, Unit: c.Org,
		Title: fmt.Sprintf("copying %s's data to %s (pool %s)", from, cp.To.Machine, cp.To.Pool), Key: "copy:" + key + "@" + apply.SnapshotStamp(started)}
	c.record(ctx, ev)
	full, err := apply.CopyMachine(ctx, c.Run, pipe, from, cp.To.Machine, cp.To.Pool, apply.SnapshotStamp(started), cp.Keep)
	took := time.Since(started).Round(time.Second)
	if err != nil {
		log.Printf("copies: %s: %v", key, err)
		ev.Status, ev.Detail = events.StatusFailed, err.Error()
		ev.Title = fmt.Sprintf("%s's data was not copied to %s", from, cp.To.Machine)
	} else {
		how := "what changed"
		if full {
			how = "all of it, a first copy"
		}
		ev.Status = events.StatusOK
		ev.Title = fmt.Sprintf("copied %s's data to %s (pool %s): %s, in %s", from, cp.To.Machine, cp.To.Pool, how, took)
	}
	c.record(ctx, ev)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.running[key] = false
	if err == nil {
		st.last[key] = started
		if b, err := json.Marshal(st.last); err == nil {
			os.WriteFile(filepath.Join(c.WorkDir, copiesState), b, 0o600)
		}
	}
}
