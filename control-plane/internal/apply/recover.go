package apply

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// RecoverEnv brings an environment's data back from a copy, when the
// machine it was on is gone or down (docs/storage.md, "Back from a copy"):
// the newest snapshot of its copy on the machine to (storage/copies.yaml
// made it, <pool>/copies/<from>/ns/...) is received where the environment
// keeps its data on to, its volumes are pointed there, and applying the
// stack afterwards starts it there. What it wrote after that snapshot is
// lost; the feed names the snapshot. Refused while its machine is up: a
// move (MoveEnv) takes the live data then. The copy stays as it was, for
// the copies to go on. recovered: whether its volumes now name to.
func RecoverEnv(ctx context.Context, run Runner, pipe Pipe, root string, s *stack.Stack, env, to string) (snapshot string, recovered bool, err error) {
	if root == "" {
		root = render.DefaultDataRoot
	}
	shares, datasets := volumeNames(s)
	if len(shares) > 0 {
		return "", false, fmt.Errorf("%s mounts the unit's shares (%s); bringing them back from a copy is not possible yet", s.Hostname(env), strings.Join(shares, ", "))
	}
	if len(datasets) == 0 {
		return "", false, fmt.Errorf("%s has no data to bring back", s.Hostname(env))
	}
	stackName := render.StackName(s, env)
	from, err := EnvNode(ctx, run, stackName)
	if err != nil {
		return "", false, err
	}
	if from == "" {
		return "", false, fmt.Errorf("%s has no volumes: there is nothing to bring back", s.Hostname(env))
	}
	if from == to {
		return "", false, fmt.Errorf("%s's data is on %s already", s.Hostname(env), to)
	}
	if NodeReady(ctx, run, from) {
		return "", false, fmt.Errorf("%s is up, with %s's live data: move it instead (a move without from: copy), which takes the data as it is now", from, s.Hostname(env))
	}
	parent := EnvDataset(root, s, env)
	onTo := WithNode(ctx, to)
	// Its copy, in whichever pool of to the copies go to.
	rel := strings.TrimPrefix(parent, strings.TrimPrefix(root, "/")+"/")
	pools, err := PoolsOn(onTo, run)
	if err != nil {
		return "", false, err
	}
	src := ""
	for _, p := range pools {
		if ds := CopiesDataset(p, from, "ns") + "/" + rel; exists(onTo, run, ds) {
			src = ds
			break
		}
	}
	if src == "" {
		return "", false, fmt.Errorf("%s keeps no copy of %s's data from %s (storage/copies.yaml copies a machine's data to another)", to, s.Hostname(env), from)
	}
	out, err := run(onTo, nil, nil, "zfs", "list", "-H", "-t", "snapshot", "-o", "name", "-s", "creation", "-d", "1", src)
	if err != nil {
		return "", false, err
	}
	snaps := strings.Fields(string(out))
	if len(snaps) == 0 {
		return "", false, fmt.Errorf("the copy %s on %s has no snapshot", src, to)
	}
	snap := snaps[len(snaps)-1]
	if exists(onTo, run, parent) {
		return "", false, fmt.Errorf("%s has data of %s already (%s): move it away or destroy it first", to, s.Hostname(env), parent)
	}
	if err := EnsureDataset(onTo, run, "/"+path.Dir(parent), ""); err != nil {
		return "", false, err
	}
	// On to alone: from the copy to where its data goes. The copy stays.
	if err := pipe(ctx, to, to, []string{"zfs", "send", "-R", snap}, []string{"zfs", "receive", "-u", parent}); err != nil {
		if exists(onTo, run, parent) {
			run(onTo, nil, nil, "zfs", "destroy", "-r", parent)
		}
		return "", false, fmt.Errorf("bringing %s back from %s: %w", parent, snap, err)
	}
	snapshot = strings.TrimPrefix(snap, src+"@")
	names := make([]string, 0, len(datasets))
	for d := range datasets {
		names = append(names, d)
	}
	slices.Sort(names)
	// The copy's datasets were received without their mountpoint (they
	// inherit none there, CopyMachine); OpenEBS mounts a volume into its
	// pods only as a legacy one. Else it set a mountpoint of its own, and
	// nginx in the pod was refused its own files until the machine rebooted.
	for _, d := range names {
		if _, err := run(onTo, nil, nil, "zfs", "set", "mountpoint=legacy", parent+"/"+render.VolumeName(s, env, d)); err != nil {
			return snapshot, false, fmt.Errorf("the data is back on %s, but not ready for its pods: %w", to, err)
		}
	}

	// Its pods were on the machine that is gone: Kubernetes never hears
	// they ended, and their claims stay in use until they are deleted.
	ns := render.Namespace(s, env)
	run(ctx, nil, nil, "kubectl", "delete", "pods", "--all", "--namespace", ns, "--force", "--grace-period", "0", "--ignore-not-found")
	var errs []error
	for _, d := range names {
		vol := render.VolumeName(s, env, d)
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolumeclaim", render.DataClaim(d), "--namespace", ns, "--ignore-not-found", "--wait", "--timeout", "120s"); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolume", vol, "--ignore-not-found", "--wait", "--timeout", "120s"); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := run(ctx, nil, nil, "kubectl", "patch", "zfsvolumes.zfs.openebs.io", vol, "--namespace", ZFSVolumes,
			"--type", "merge", "--patch", `{"spec":{"ownerNodeID":"`+to+`"}}`); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return snapshot, true, fmt.Errorf("the data is on %s, but its volumes were not all pointed there: %w", to, err)
	}
	return snapshot, true, nil
}

// NodeReady tells whether the machine node is there and Ready.
func NodeReady(ctx context.Context, run Runner, node string) bool {
	out, err := run(ctx, nil, nil, "kubectl", "get", "node", node, "--output", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
	return err == nil && strings.TrimSpace(string(out)) == "True"
}
