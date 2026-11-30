package apply

import (
	"context"
	"fmt"
	"path"
	"strings"

	"garrison/control-plane/internal/render"
)

// Copies of a machine's data on another machine (docs/storage.md, Copies
// and backups): every unit's datasets there, garrison/ns with all below it,
// and the platform's, garrison/system, each sent as one replication stream (zfs send -R), after the first only what
// changed since the last copy (-I). The copy keeps the snapshots, Sanoid's
// and the deployer's, so any of them can be brought back from it; it is
// never mounted. A disk that dies leaves the copy on the other machine.

// CopySnapshot names the snapshots a copy sends.
const CopySnapshot = "copy-"

// CopiesDataset is where a pool holds the copies of another machine's
// data: <pool>/copies/<machine>/ns, and /system.
func CopiesDataset(pool, machine, what string) string {
	return pool + "/copies/" + machine + "/" + what
}

// unitsDataset is the dataset of every unit's data on a machine.
func unitsDataset() string { return strings.TrimPrefix(render.DefaultDataRoot, "/") }

// copied are the datasets a copy takes, below the machine's pool: the
// units' data, and the platform's (on the main machine).
var copied = []string{"ns", "system"}

// CopyMachine copies the data of the machine from into the pool of the
// machine to, as a snapshot copy-<stamp>, and keeps the newest keep copy
// snapshots on both. full: whether it sent everything, as there was no
// earlier copy both have.
func CopyMachine(ctx context.Context, run Runner, pipe Pipe, from, to, pool, stamp string, keep int) (full bool, err error) {
	srcPool := strings.Split(unitsDataset(), "/")[0]
	if from == to && pool == srcPool {
		return false, fmt.Errorf("a copy of %s into its own pool %s is no copy: name another machine, or another pool", from, pool)
	}
	for _, what := range copied {
		f, err := copyDataset(ctx, run, pipe, from, to, srcPool+"/"+what, CopiesDataset(pool, from, what), CopySnapshot+to+"-"+pool+"-", stamp, keep)
		full = full || f
		if err != nil {
			return full, err
		}
	}
	return full, nil
}

// copyDataset copies src on from, with all below it, to dst on to, as
// snapshots named prefix<stamp>: each copy of a machine's data has its own,
// so copies to two places do not drop each other's last one.
func copyDataset(ctx context.Context, run Runner, pipe Pipe, from, to, src, dst, prefix, stamp string, keep int) (full bool, err error) {
	onFrom, onTo := WithNode(ctx, from), WithNode(ctx, to)
	if !exists(onFrom, run, src) {
		return false, nil // no such data there
	}
	snap := src + "@" + prefix + stamp
	if _, err := run(onFrom, nil, nil, "zfs", "snapshot", "-r", snap); err != nil {
		return false, err
	}
	// The copies' parent is never mounted, nor is anything below it, which
	// inherits it: a copy must not cover the data it copies.
	parent := path.Dir(dst)
	if !exists(onTo, run, parent) {
		if _, err := run(onTo, nil, nil, "zfs", "create", "-p", "-o", "mountpoint=none", "-o", "canmount=off", parent); err != nil {
			return false, err
		}
	}
	base := ""
	if exists(onTo, run, dst) {
		theirs, err := listSnapshots(onTo, run, dst, 1)
		if err != nil {
			return false, err
		}
		for i := len(theirs) - 1; i >= 0 && base == ""; i-- {
			if strings.HasPrefix(theirs[i].Name, prefix) && exists(onFrom, run, src+"@"+theirs[i].Name) {
				base = theirs[i].Name
			}
		}
	}
	send := []string{"zfs", "send", "-R", snap}
	if base != "" {
		send = []string{"zfs", "send", "-R", "-I", "@" + base, snap}
	}
	// -F: the copy follows its source, snapshots and datasets gone there
	// go here too; -x mountpoint: it inherits the parent's none.
	recv := []string{"zfs", "receive", "-u", "-F", "-x", "mountpoint", dst}
	if base == "" && exists(onTo, run, dst) {
		// A copy that has no snapshot in common with its source cannot be
		// added to: it is made again.
		if _, err := run(onTo, nil, nil, "zfs", "destroy", "-r", dst); err != nil {
			return false, err
		}
	}
	if err := pipe(ctx, from, to, send, recv); err != nil {
		run(onFrom, nil, nil, "zfs", "destroy", "-r", snap)
		return base == "", fmt.Errorf("copying %s of %s to %s: %w", src, from, to, err)
	}
	if err := prune(onFrom, run, src, prefix, keep); err != nil {
		return base == "", err
	}
	return base == "", prune(onTo, run, dst, prefix, keep)
}

// OffsiteSnapshot names the snapshots an off-site backup sends.
const OffsiteSnapshot = "offsite-"

// Offsite are the datasets of a machine an off-site backup takes, below
// its pool, by their names in the backup: ns.zfs and system.zfs.
func Offsite(ctx context.Context, run Runner, node string) []string {
	var out []string
	pool := strings.Split(unitsDataset(), "/")[0]
	for _, what := range copied {
		if exists(WithNode(ctx, node), run, pool+"/"+what) {
			out = append(out, pool+"/"+what)
		}
	}
	return out
}

// SnapshotForOffsite takes the snapshot an off-site backup of ds sends,
// recursively, and drops the earlier ones: restic keeps the history, so
// the machine keeps none of them.
func SnapshotForOffsite(ctx context.Context, run Runner, node, ds, stamp string) (string, error) {
	on := WithNode(ctx, node)
	snap := ds + "@" + OffsiteSnapshot + stamp
	if _, err := run(on, nil, nil, "zfs", "snapshot", "-r", snap); err != nil {
		return "", err
	}
	return snap, prune(on, run, ds, OffsiteSnapshot, 1)
}
