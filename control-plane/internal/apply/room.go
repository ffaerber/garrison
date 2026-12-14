package apply

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// A planned volume of a stack: its pool and its size in bytes.
type planned struct {
	Pool  string
	Bytes int64
}

// ErrNoRoom refuses a new or bigger volume: the apps' volumes on Machine's
// Pool would add up to Would bytes, more than the Room it has for them.
type ErrNoRoom struct {
	Machine, Pool string
	Would, Room   int64
}

func (e *ErrNoRoom) Error() string {
	return fmt.Sprintf("the volumes on %s/%s would add up to %s, %s more than the %s it has for apps (its pool less the headroom and the platform's room). "+
		"Give the volume a smaller size, put the app on another pool or machine (a request in moves/), or make room there: an environment no longer needed, or a smaller volume of another app",
		e.Machine, e.Pool, gib(e.Would), gib(e.Would-e.Room), gib(e.Room))
}

func gib(n int64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB" }

// checkRoom refuses volumes of a stack, want by name, that would make the
// sizes of the apps' volumes on node add up past a pool's room for them:
// what its <pool>/ns uses plus what it may still use, which the headroom
// and the platform's reservations already left out. Shares are not
// counted: their size is nominal. Only a growth is refused, so a machine
// over its room already (from before) keeps deploying what it has. A pool
// whose room cannot be read is not checked (docs/storage.md, "Space").
func checkRoom(ctx context.Context, run Runner, node string, want map[string]planned) error {
	all, err := volumesOf(ctx, run, "!"+LabelShare)
	if err != nil {
		return err
	}
	before, after := map[string]int64{}, map[string]int64{}
	seen := map[string]bool{}
	for _, z := range all {
		if z.Spec.OwnerNodeID != node {
			continue
		}
		pool, _, _ := strings.Cut(z.Spec.PoolName, "/")
		n, _ := strconv.ParseInt(z.Spec.Capacity, 10, 64)
		before[pool] += n
		if w, ok := want[z.Metadata.Name]; ok {
			seen[z.Metadata.Name] = true
			after[w.Pool] += w.Bytes
		} else {
			after[pool] += n
		}
	}
	for name, w := range want {
		if !seen[name] {
			after[w.Pool] += w.Bytes
		}
	}
	for pool, would := range after {
		if would <= before[pool] {
			continue
		}
		out, err := run(ctx, nil, nil, "zfs", "get", "-Hp", "-o", "value", "used,available", pool+"/ns")
		if err != nil {
			continue
		}
		f := strings.Fields(string(out))
		if len(f) != 2 {
			continue
		}
		used, err1 := strconv.ParseInt(f[0], 10, 64)
		avail, err2 := strconv.ParseInt(f[1], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		if room := used + avail; would > room {
			return &ErrNoRoom{Machine: node, Pool: pool, Would: would, Room: room}
		}
	}
	return nil
}
