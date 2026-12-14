package gitops

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// makePools makes each pool of garrison's storage/pools.yaml that its
// machine lacks (apply.MakePool), once per spec: one refused or failed is
// tried again when its entry changes, or after the deployer restarts. A
// machine not joined yet is tried at every sync. The feed says what was
// made, or why not (docs/storage.md, "Pools by kind of disk").
func (c *Config) makePools(ctx context.Context, cfgDir string) {
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.PoolsFile))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var ps *stack.Pools
	if err == nil {
		ps, err = stack.ParsePools(data)
	}
	if err != nil {
		log.Printf("pools: %s/config/%s: %v", c.Org, stack.PoolsFile, err)
		return
	}
	if len(ps.Pools) == 0 {
		return
	}
	nodes, err := apply.Nodes(ctx, c.Run)
	if err != nil {
		log.Printf("pools: the machines: %v", err)
		return
	}
	if c.pools == nil {
		c.pools = map[string]string{}
	}
	for _, p := range ps.Pools {
		key, spec := p.Machine+"/"+p.Name, fmt.Sprintf("%+v", p)
		if c.pools[key] == spec || !slices.Contains(nodes, p.Machine) {
			continue
		}
		c.pools[key] = spec
		layout := p.Layout
		if layout == "" {
			layout = "one disk"
		}
		made, err := apply.MakePool(ctx, c.Run, p)
		ev := events.Event{Kind: events.KindPool, Unit: c.Org, Key: "pool:" + key}
		switch {
		case err != nil:
			log.Printf("pools: %s: %v", key, err)
			ev.Status, ev.Detail = events.StatusFailed, strings.TrimPrefix(strings.TrimPrefix(err.Error(), apply.ErrPoolRefused.Error()), "\n")
			ev.Title = fmt.Sprintf("the pool %s on %s was not made", p.Name, p.Machine)
		case made:
			ev.Status = events.StatusOK
			ev.Title = fmt.Sprintf("made the pool %s on %s: %s, %s of %s", p.Name, p.Machine, p.ClassOf(), layout, strings.Join(p.Disks, ", "))
		default:
			continue // there already
		}
		c.record(ctx, ev)
	}
}
