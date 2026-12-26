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
	"sync"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/durable"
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
	// tried is when each copy last started, in this run of the deployer:
	// one that failed waits as long as one that worked.
	tried  map[string]time.Time
	loaded bool
	// asked is each copy copies.yaml asks for now, with how often, and
	// since when the deployer knows it (for one never made yet).
	asked map[string]askedCopy
}

// askedCopy is a copy copies.yaml asks for: how often, and since when.
type askedCopy struct {
	Every time.Duration
	Since time.Time
}

// CopyMetrics are, for each copy copies.yaml asks for, when it last
// succeeded (or, never yet, since when it is asked for) and how often it
// is to run, in Prometheus's text format, for the deployer's /metrics:
// the alert CopyLate fires when one is three turns late.
func (c *Config) CopyMetrics() string {
	st := &c.copies
	st.mu.Lock()
	defer st.mu.Unlock()
	keys := make([]string, 0, len(st.asked))
	for k := range st.asked {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString("# HELP garrison_copy_last_success_seconds When a copy of a machine's data to another last succeeded; since when it is asked for if never.\n# TYPE garrison_copy_last_success_seconds gauge\n")
	for _, k := range keys {
		from, to, pool := copyLabels(k)
		at := st.last[k]
		if at.IsZero() {
			at = st.asked[k].Since
		}
		fmt.Fprintf(&b, "garrison_copy_last_success_seconds{from=%q,to=%q,pool=%q} %d\n", from, to, pool, at.Unix())
	}
	b.WriteString("# HELP garrison_copy_every_seconds How often a copy is to run (storage/copies.yaml).\n# TYPE garrison_copy_every_seconds gauge\n")
	for _, k := range keys {
		from, to, pool := copyLabels(k)
		fmt.Fprintf(&b, "garrison_copy_every_seconds{from=%q,to=%q,pool=%q} %d\n", from, to, pool, int64(st.asked[k].Every.Seconds()))
	}
	return b.String()
}

// copyLabels splits a copy's key, "<from>-><to>/<pool>".
func copyLabels(key string) (from, to, pool string) {
	from, rest, _ := strings.Cut(key, "->")
	to, pool, _ = strings.Cut(rest, "/")
	return from, to, pool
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
		st.last, st.running, st.tried, st.loaded = map[string]time.Time{}, map[string]bool{}, map[string]time.Time{}, true
		if b, err := os.ReadFile(filepath.Join(c.WorkDir, copiesState)); err == nil {
			json.Unmarshal(b, &st.last)
		}
	}
	now := time.Now()
	asked := map[string]askedCopy{}
	defer func() { st.asked = asked }()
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
			since := now
			if a, ok := st.asked[key]; ok {
				since = a.Since
			}
			asked[key] = askedCopy{Every: cp.Every, Since: since}
			if st.running[key] || now.Sub(st.last[key]) < cp.Every || now.Sub(st.tried[key]) < cp.Every || !slices.Contains(nodes, f) {
				continue
			}
			// Not while either machine is down: a copy would snapshot the
			// data and fail to send it. CopyLate tells when that lasts.
			if !apply.NodeReady(ctx, c.Run, f) || !apply.NodeReady(ctx, c.Run, cp.To.Machine) {
				continue
			}
			st.running[key], st.tried[key] = true, now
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
			durable.Write(filepath.Join(c.WorkDir, copiesState), b, 0o600)
		}
	}
}
