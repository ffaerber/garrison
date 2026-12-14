package apply

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"garrison/control-plane/internal/stack"
)

// Pools (docs/storage.md, "Pools by kind of disk"): a machine may have
// several ZFS pools; those Garrison keeps data in have a dataset
// <pool>/ns, as the installer's pool garrison has. A new volume goes on
// the pool its stack names, or the fastest of the kind of disk it names,
// or the machine's fastest; a volume once made stays on its pool.

// DefaultPool is the installer's pool.
const DefaultPool = "garrison"

// rank orders the kinds of disk, the fastest highest.
var rank = map[string]int{"nvme": 3, "ssd": 2, "hdd": 1, "file": 0}

// PoolsOn lists the pools of the machine in ctx (WithNode) that hold
// Garrison's data: those with a dataset <pool>/ns.
func PoolsOn(ctx context.Context, run Runner) ([]string, error) {
	out, err := run(ctx, nil, nil, "zfs", "list", "-H", "-o", "name", "-t", "filesystem", "-d", "1")
	if err != nil {
		return nil, err
	}
	var pools []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// The installer's pool always: a machine has no garrison/ns until
		// its first volume.
		if p, rest, ok := strings.Cut(l, "/"); (ok && rest == "ns" || l == DefaultPool) && !slices.Contains(pools, p) {
			pools = append(pools, p)
		}
	}
	slices.Sort(pools)
	return pools, nil
}

// choosePool picks the pool on node for a new volume v among pools, with
// kinds the kind of disk of each pool by "<machine>/<pool>" (unknown ones
// count as the slowest). A pool in trouble (a drive that dropped out,
// errors, SMART failing) is passed over for one without that fits, even a
// slower one; it is chosen only if no other fits, or the volume names it.
func choosePool(node string, pools []string, kinds, trouble map[string]string, v stack.Volume) (string, error) {
	describe := func() string {
		var each []string
		for _, p := range pools {
			k := kinds[node+"/"+p]
			if k == "" {
				k = "kind not known yet"
			}
			each = append(each, fmt.Sprintf("%s (%s)", p, k))
		}
		if len(each) == 0 {
			return "none"
		}
		return strings.Join(each, ", ")
	}
	if v.Pool != "" {
		if slices.Contains(pools, v.Pool) {
			return v.Pool, nil
		}
		return "", fmt.Errorf("the volume %s names the pool %s, which %s does not have; its pools: %s", v.Dataset, v.Pool, node, describe())
	}
	best := ""
	for _, p := range pools {
		k, known := kinds[node+"/"+p]
		if v.Class != "" && (!known || k != v.Class) {
			continue
		}
		if best == "" {
			best = p
			continue
		}
		if tp, tb := trouble[node+"/"+p] != "", trouble[node+"/"+best] != ""; tp != tb {
			if !tp {
				best = p
			}
			continue
		}
		if better(p, best, kinds[node+"/"+p], kinds[node+"/"+best]) {
			best = p
		}
	}
	if best == "" {
		if v.Class != "" {
			return "", fmt.Errorf("the volume %s wants a pool of %s disks, which %s does not have; its pools: %s", v.Dataset, v.Class, node, describe())
		}
		return "", fmt.Errorf("%s has no pool for Garrison's data (a dataset <pool>/ns)", node)
	}
	return best, nil
}

// better tells whether pool a, of kind ka, is to be chosen over b: a faster
// kind, else the installer's pool, else the first by name.
func better(a, b, ka, kb string) bool {
	ra, ok := rank[ka]
	if !ok {
		ra = -1
	}
	rb, ok := rank[kb]
	if !ok {
		rb = -1
	}
	if ra != rb {
		return ra > rb
	}
	if (a == DefaultPool) != (b == DefaultPool) {
		return a == DefaultPool
	}
	return a < b
}

// PoolRoot is where a pool keeps Garrison's data, as render's DataRoot.
func PoolRoot(pool string) string { return "/" + pool + "/ns" }

// rootsOn are where the machine in ctx keeps Garrison's data: root (the
// installer's pool's, or a test's) first, then each other pool's. Just
// root when the pools cannot be listed.
func rootsOn(ctx context.Context, run Runner, root string) []string {
	roots := []string{root}
	pools, err := PoolsOn(ctx, run)
	if err != nil {
		return roots
	}
	for _, p := range pools {
		if r := PoolRoot(p); r != root {
			roots = append(roots, r)
		}
	}
	return roots
}
