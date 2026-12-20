package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// The volumes of an environment and the shares of a unit are ZFSVolumes of
// OpenEBS ZFS LocalPV, in the namespace garrison, which the deployer writes
// itself (static volumes): so it chooses the machine, and the datasets keep
// Garrison's layout (render, "An environment's volume and a unit's share").
// OpenEBS's agent on the machine creates each dataset; the ZFSVolume is
// never deleted by the deployer, which would destroy it.

// ZFSVolumes is the namespace of the ZFSVolumes (garrison/openebs).
const ZFSVolumes = "garrison"

// SandboxNamespace is where the agents' sandboxes run; a unit's media share
// has a PersistentVolume and claim there too (MediaClaim).
const SandboxNamespace = "garrison-sandboxes"

// MediaShare is the share of a unit that is its media library, which its
// agents' sandboxes mount.
const MediaShare = "media"

// MediaClaim is the claim of a unit's media share in SandboxNamespace.
func MediaClaim(unit string) string { return "media-" + unit }

// LabelShare names a share's ZFSVolume.
const LabelShare = "garrison.io/share"

// zfsVolume is what the deployer reads of a ZFSVolume.
type zfsVolume struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		OwnerNodeID string `json:"ownerNodeID"`
		PoolName    string `json:"poolName"` // its parent dataset, <pool>/ns/...
		Capacity    string `json:"capacity"` // its size in bytes
	} `json:"spec"`
}

// volumesOf lists the ZFSVolumes with the label selector.
func volumesOf(ctx context.Context, run Runner, selector string) ([]zfsVolume, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "zfsvolumes.zfs.openebs.io", "--namespace", ZFSVolumes, "--selector", selector, "--output", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []zfsVolume `json:"items"`
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("kubectl get zfsvolumes: %w", err)
	}
	return l.Items, nil
}

// EnvNode is the machine that holds an environment's data, from its
// ZFSVolumes, or "" if it has none yet.
func EnvNode(ctx context.Context, run Runner, stackName string) (string, error) {
	vols, err := volumesOf(ctx, run, render.LabelStack+"="+stackName)
	if err != nil || len(vols) == 0 {
		return "", err
	}
	return vols[0].Spec.OwnerNodeID, nil
}

// shareNode is the machine that holds a unit's share, or "".
func shareNode(ctx context.Context, run Runner, unit, share string) (string, error) {
	vols, err := volumesOf(ctx, run, render.LabelUnit+"="+unit+","+LabelShare+"="+share)
	if err != nil || len(vols) == 0 {
		return "", err
	}
	return vols[0].Spec.OwnerNodeID, nil
}

// roomiest is the machine whose pool has the most free space, from
// OpenEBS's ZFSNodes; the main one if none says so.
func roomiest(ctx context.Context, run Runner) (string, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "zfsnodes.zfs.openebs.io", "--namespace", ZFSVolumes, "--output", "json")
	if err != nil {
		return "", err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Pools []struct {
				Name string `json:"name"`
				Free string `json:"free"`
			} `json:"pools"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return "", fmt.Errorf("kubectl get zfsnodes: %w", err)
	}
	pool := strings.Split(strings.TrimPrefix(render.DefaultDataRoot, "/"), "/")[0]
	best, most := "", int64(-1)
	for _, n := range l.Items {
		for _, p := range n.Pools {
			if p.Name != pool {
				continue
			}
			if free, err := sizeBytes(p.Free); err == nil && free > most {
				best, most = n.Metadata.Name, free
			}
		}
	}
	if best == "" {
		return MainNode(ctx, run)
	}
	return best, nil
}

// PlaceEnv is the machine for an environment's data: where its volumes and
// the shares it mounts are, or, for one with none of them yet, the machine
// with the most free space. "" for a stack without volumes. An error if they
// are on different machines: a pod runs on one machine, and ZFS data stays
// on its own, so the deploy stops there, before anything changes, instead of
// leaving a pod that never mounts its volumes.
func PlaceEnv(ctx context.Context, run Runner, s *stack.Stack, env string) (string, error) {
	return PlaceEnvAt(ctx, run, s, env, "")
}

// PlaceEnvAt is PlaceEnv with the environment's own data on the machine
// own, as it will be after a move ("": where it is): a migration's later
// steps are checked so, before its moves ran.
func PlaceEnvAt(ctx context.Context, run Runner, s *stack.Stack, env, own string) (string, error) {
	shares, datasets := volumeNames(s)
	if len(shares)+len(datasets) == 0 {
		return "", nil
	}
	where := map[string][]string{} // machine -> what is there
	refused := &ErrMachines{Env: s.Hostname(env), Stack: s.Name, Environment: env, Shares: map[string]string{}}
	n := own
	if n == "" {
		var err error
		if n, err = EnvNode(ctx, run, render.StackName(s, env)); err != nil {
			return "", err
		}
	}
	if n != "" && len(datasets) > 0 {
		where[n] = append(where[n], "its own data")
		refused.Own = n
	}
	for _, sh := range shares {
		owner, name := stack.SplitShare(s.Unit, sh)
		n, err := shareNode(ctx, run, owner, name)
		if err != nil {
			return "", err
		}
		if n != "" {
			where[n] = append(where[n], "the share "+sh)
			refused.Shares[sh] = n
		}
	}
	switch len(where) {
	case 0:
		return roomiest(ctx, run)
	case 1:
		for n := range where {
			return n, nil
		}
	}
	var parts []string
	for _, n := range slices.Sorted(maps.Keys(where)) {
		parts = append(parts, strings.Join(where[n], " and ")+" on "+n)
	}
	return "", fmt.Errorf("%w (%s): an app runs on one machine, and its data must be there. %s",
		refused, strings.Join(parts, "; "), refused.WaysOut())
}

// ErrMachines is PlaceEnv's refusal of an environment whose data is on more
// than one machine: its own data on Own ("" for none yet), each share it
// mounts on the machine of Shares.
type ErrMachines struct {
	Env, Stack, Environment, Own string
	Shares                       map[string]string
}

func (e *ErrMachines) Error() string {
	return e.Env + " would mount data of more than one machine"
}

// WaysOut says how to get there, as steps a person or an agent can
// propose (docs/storage.md, When data would be on two machines): with its
// own data elsewhere than the shares, which are all on one machine, the
// environment moves there first, without them; with shares on several
// machines, it mounts those of one. Moving a share is not built yet.
func (e *ErrMachines) WaysOut() string {
	machines := map[string][]string{}
	for sh, n := range e.Shares {
		machines[n] = append(machines[n], sh)
	}
	var ways []string
	if len(machines) == 1 && e.Own != "" {
		var to string
		for n := range machines {
			to = n
		}
		ways = append(ways, fmt.Sprintf("move it to %s first, without the share: moves/%s.yaml with stack: %s, environment: %s, to: %s; once it runs there, mount the share. "+
			"Or both in this one change: add migrations/%s.yaml with the steps move {stack: %s, environment: %s, to: %s}, then apply {stack: %s, environment: %s}",
			to, e.Stack, e.Stack, e.Environment, to, e.Stack, e.Stack, e.Environment, to, e.Stack, e.Environment))
	} else {
		var each []string
		for _, n := range slices.Sorted(maps.Keys(machines)) {
			sh := machines[n]
			slices.Sort(sh)
			each = append(each, strings.Join(sh, ", ")+" on "+n)
		}
		ways = append(ways, "mount only shares of one machine ("+strings.Join(each, "; ")+")")
	}
	ways = append(ways, "or leave the share out. Moving a share to another machine is not possible yet")
	return "Ways out: " + strings.Join(ways, "; ") + "."
}

// volumeNames are the shares and the datasets a stack mounts, each once,
// sorted, with each dataset's volume (its size, pool or class).
func volumeNames(s *stack.Stack) (shares []string, datasets map[string]stack.Volume) {
	datasets = map[string]stack.Volume{}
	seen := map[string]bool{}
	for _, name := range s.ServiceNames() {
		for _, v := range s.Services[name].Volumes {
			if v.Share != "" {
				if !seen[v.Share] {
					seen[v.Share] = true
					shares = append(shares, v.Share)
				}
			} else {
				datasets[v.Dataset] = v
			}
		}
	}
	sort.Strings(shares)
	return shares, datasets
}

// ensureVolumes makes an environment's volumes and shares on node, the
// machine PlaceEnv chose: their parent datasets, each ZFSVolume, and the
// PersistentVolumes its claims bind (render). An existing dataset from before
// OpenEBS is adopted first (adopt).
func ensureVolumes(ctx context.Context, run Runner, s *stack.Stack, o render.Options, node string) error {
	shares, datasets := volumeNames(s)
	if len(shares)+len(datasets) == 0 {
		return nil
	}
	ctx = WithNode(ctx, node)
	stackName := render.StackName(s, o.Environment)
	ns := render.Namespace(s, o.Environment)
	labels := map[string]string{render.LabelUnit: s.Unit, render.LabelApp: s.Name, render.LabelEnvironment: o.Environment, render.LabelStack: stackName}
	if len(datasets) > 0 {
		// A volume made stays on its pool; a new one goes on the pool
		// chosen for it (choosePool).
		have := map[string]string{}
		made, err := volumesOf(ctx, run, render.LabelStack+"="+stackName)
		if err != nil {
			return err
		}
		for _, z := range made {
			have[z.Metadata.Name] = z.Spec.PoolName
		}
		var pools []string
		parents := map[string]bool{}
		def := render.EnvParent(o.DataRoot, s, o.Environment)
		names := make([]string, 0, len(datasets))
		for d := range datasets {
			names = append(names, d)
		}
		sort.Strings(names)
		parentOf := map[string]string{}
		want := map[string]planned{}
		for _, d := range names {
			vol := render.VolumeName(s, o.Environment, d)
			parent := have[vol]
			if parent == "" {
				if pools == nil {
					if pools, err = PoolsOn(ctx, run); err != nil {
						return err
					}
				}
				p, err := choosePool(node, pools, o.PoolKinds, o.PoolTrouble, datasets[d])
				if err != nil {
					return err
				}
				parent = render.EnvParent(PoolRoot(p), s, o.Environment)
			}
			parentOf[d] = parent
			n, err := sizeBytes(datasets[d].Size)
			if err != nil {
				return err
			}
			pool, _, _ := strings.Cut(parent, "/")
			want[vol] = planned{Pool: pool, Bytes: n}
		}
		if err := checkRoom(ctx, run, node, want); err != nil {
			return err
		}
		for _, d := range names {
			size := datasets[d].Size
			vol := render.VolumeName(s, o.Environment, d)
			parent := parentOf[d]
			if !parents[parent] {
				if err := EnsureDataset(ctx, run, "/"+parent, ""); err != nil {
					return err
				}
				parents[parent] = true
			}
			// A dataset from before OpenEBS, only ever on the installer's pool.
			if parent == def {
				if err := adopt(ctx, run, parent+"/"+d, parent+"/"+vol, size); err != nil {
					return err
				}
			}
			// Shared: a job runs in its service's container, with its
			// volumes, beside the service's pod (render.Job).
			if err := ensureZFSVolume(ctx, run, vol, parent, node, size, true, labels); err != nil {
				return err
			}
			if err := ensurePV(ctx, run, vol, vol, parent, node, size, ns, render.DataClaim(d), labels); err != nil {
				return err
			}
		}
	}
	for _, sh := range shares {
		owner, name := stack.SplitShare(s.Unit, sh)
		if owner == s.Unit {
			if err := EnsureShare(ctx, run, o.DataRoot, s.Unit, sh, node); err != nil {
				return err
			}
		} else if n, err := shareNode(ctx, run, owner, name); err != nil {
			return err
		} else if n == "" {
			// Another unit's share is its to make, by a stack of its own.
			return fmt.Errorf("the share %s does not exist yet: a stack of %s that mounts %s makes it", sh, owner, name)
		}
		if err := ensurePV(ctx, run, render.SharePV(owner, name, ns), render.ShareVolume(owner, name), render.ShareParent(o.DataRoot, owner), node,
			render.ShareSize, ns, render.ShareClaim(sh), labels); err != nil {
			return err
		}
	}
	return nil
}

// EnsureShare makes a unit's share on node, if it has none yet: its dataset
// and its ZFSVolume, shared, so several namespaces mount it. The media share
// also gets its PersistentVolume and claim in the sandboxes' namespace.
func EnsureShare(ctx context.Context, run Runner, root, unit, share, node string) error {
	if root == "" {
		root = render.DefaultDataRoot
	}
	ctx = WithNode(ctx, node)
	parent := render.ShareParent(root, unit)
	if err := EnsureDataset(ctx, run, "/"+parent, ""); err != nil {
		return err
	}
	if err := adopt(ctx, run, parent+"/"+share, render.ShareDataset(root, unit, share), render.ShareSize); err != nil {
		return err
	}
	labels := map[string]string{render.LabelUnit: unit, LabelShare: share}
	vol := render.ShareVolume(unit, share)
	if err := ensureZFSVolume(ctx, run, vol, parent, node, render.ShareSize, true, labels); err != nil {
		return err
	}
	if share != MediaShare {
		return nil
	}
	pv := render.SharePV(unit, share, SandboxNamespace)
	if err := ensurePV(ctx, run, pv, vol, parent, node, render.ShareSize, SandboxNamespace, MediaClaim(unit), labels); err != nil {
		return err
	}
	claim, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{"name": MediaClaim(unit), "namespace": SandboxNamespace, "labels": labels},
		"spec": map[string]any{"accessModes": []string{"ReadWriteOnce"}, "storageClassName": render.StorageClass, "volumeName": pv,
			"resources": map[string]any{"requests": map[string]string{"storage": render.ClaimRequest}}}})
	if err != nil {
		return err
	}
	_, err = run(ctx, nil, claim, "kubectl", "apply", "--filename", "-")
	return err
}

// adopt renames a dataset made before OpenEBS (old, mounted on the host) to
// the name its ZFSVolume gives it (ds), and makes its mountpoint legacy, so
// OpenEBS mounts it into the pods; its size becomes its limits (setLimits),
// which OpenEBS sets only on the datasets it creates. Nothing if old does not exist.
func adopt(ctx context.Context, run Runner, old, ds, size string) error {
	if !exists(ctx, run, old) || exists(ctx, run, ds) {
		return nil
	}
	if _, err := run(ctx, nil, nil, "zfs", "rename", old, ds); err != nil {
		return err
	}
	if _, err := run(ctx, nil, nil, "zfs", "set", "mountpoint=legacy", ds); err != nil {
		return err
	}
	return setLimits(ctx, run, ds, size)
}

// LimitsLabel marks a ZFSVolume whose dataset has the limits of setLimits;
// one without it (made before) gets them at the next deploy.
const LimitsLabel = "garrison.io/limits"

// limitArgs are the ZFS properties of a volume of size: its live data
// capped at size (refquota), its snapshots apart (no quota). With quota,
// snapshots counted against the app's size, and enough of them stopped its
// writes. Its snapshots are kept to as much again by the zfs pod, which
// drops the oldest past that (garrison/openebs/zfs-metrics.sh, prune;
// docs/storage.md, "Space").
func limitArgs(size string) ([]string, error) {
	n, err := sizeBytes(size)
	if err != nil {
		return nil, err
	}
	return []string{"refquota=" + strconv.FormatInt(n, 10), "quota=none"}, nil
}

// setLimits sets the limits of a volume of size on the dataset ds.
func setLimits(ctx context.Context, run Runner, ds, size string) error {
	props, err := limitArgs(size)
	if err != nil {
		return err
	}
	_, err = run(ctx, nil, nil, "zfs", append(append([]string{"set"}, props...), ds)...)
	return err
}

// ensureZFSVolume creates the ZFSVolume name, of a dataset under parent on
// node, unless it exists: OpenEBS's agent there creates the dataset, with
// size as its refquota, or takes the one that is there. An existing one
// keeps its machine; if its size changed, or it has no limits yet, the
// deployer sets the size as its capacity and its dataset's limits
// (setLimits), larger or smaller. (A claim cannot
// shrink, and OpenEBS grows a dataset only through its claim, so claims
// request render.ClaimRequest and the size lives here and in the PV.)
// A shared one may be mounted by several pods at once; one made before
// without it is marked shared.
func ensureZFSVolume(ctx context.Context, run Runner, name, parent, node, size string, shared bool, labels map[string]string) error {
	n, err := sizeBytes(size)
	if err != nil {
		return err
	}
	if out, err := run(ctx, nil, nil, "kubectl", "get", "zfsvolumes.zfs.openebs.io", name, "--namespace", ZFSVolumes,
		"--output", `jsonpath={.spec.capacity} {.metadata.labels.garrison\.io/limits} {.spec.shared}`); err == nil {
		capacity := strconv.FormatInt(n, 10)
		f := strings.Fields(string(out))
		for len(f) < 3 {
			f = append(f, "")
		}
		have, limits := f[0], f[1]
		if shared && f[2] != "yes" {
			if _, err := run(ctx, nil, nil, "kubectl", "patch", "zfsvolumes.zfs.openebs.io", name, "--namespace", ZFSVolumes,
				"--type", "merge", "--patch", `{"spec":{"shared":"yes"}}`); err != nil {
				return err
			}
		}
		if have == capacity && limits == "refquota" {
			return nil
		}
		// A dataset OpenEBS has not made yet gets its limits next time.
		if !exists(ctx, run, parent+"/"+name) {
			return nil
		}
		if err := setLimits(ctx, run, parent+"/"+name, size); err != nil {
			return err
		}
		_, err = run(ctx, nil, nil, "kubectl", "patch", "zfsvolumes.zfs.openebs.io", name, "--namespace", ZFSVolumes,
			"--type", "merge", "--patch", `{"metadata":{"labels":{"`+LimitsLabel+`":"refquota"}},"spec":{"capacity":"`+capacity+`"}}`)
		return err
	}
	// OpenEBS makes the dataset with refquota at capacity and no quota,
	// the limits of setLimits: it is marked LimitsLabel from the start, as
	// the next deploy may be a long time off.
	marked := map[string]string{LimitsLabel: "refquota"}
	for k, v := range labels {
		marked[k] = v
	}
	spec := map[string]any{"capacity": strconv.FormatInt(n, 10), "fsType": "zfs", "ownerNodeID": node, "poolName": parent, "volumeType": "DATASET", "quotaType": "refquota"}
	if shared {
		spec["shared"] = "yes"
	}
	obj, err := json.Marshal(map[string]any{"apiVersion": "zfs.openebs.io/v1", "kind": "ZFSVolume",
		"metadata": map[string]any{"name": name, "namespace": ZFSVolumes, "labels": marked}, "spec": spec})
	if err != nil {
		return err
	}
	_, err = run(ctx, nil, obj, "kubectl", "create", "--filename", "-")
	return err
}

// ensurePV applies the PersistentVolume name of the ZFSVolume vol (under
// parent, on node), bound to the claim ns/claim. One released by a claim
// deleted meanwhile is freed for the claim again.
func ensurePV(ctx context.Context, run Runner, name, vol, parent, node, size, ns, claim string, labels map[string]string) error {
	obj, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]any{"name": name, "labels": labels},
		"spec": map[string]any{
			"capacity":                      map[string]string{"storage": size},
			"accessModes":                   []string{"ReadWriteOnce"},
			"persistentVolumeReclaimPolicy": "Retain",
			"storageClassName":              render.StorageClass,
			"claimRef":                      map[string]string{"namespace": ns, "name": claim},
			"csi": map[string]any{"driver": "zfs.csi.openebs.io", "fsType": "zfs", "volumeHandle": vol,
				"volumeAttributes": map[string]string{"openebs.io/poolname": parent}},
			"nodeAffinity": map[string]any{"required": map[string]any{"nodeSelectorTerms": []any{map[string]any{
				"matchExpressions": []any{map[string]any{"key": "openebs.io/nodeid", "operator": "In", "values": []string{node}}}}}}},
		}})
	if err != nil {
		return err
	}
	if _, err := run(ctx, nil, obj, "kubectl", "apply", "--filename", "-"); err != nil {
		return err
	}
	out, err := run(ctx, nil, nil, "kubectl", "get", "persistentvolume", name, "--output", "jsonpath={.status.phase}")
	if err == nil && strings.TrimSpace(string(out)) == "Released" {
		_, err = run(ctx, nil, nil, "kubectl", "patch", "persistentvolume", name, "--type", "merge", "--patch", `{"spec":{"claimRef":{"uid":null,"resourceVersion":null}}}`)
	}
	return err
}

// sizeBytes is a size such as 5Gi (the stack file's) or 7971764Ki (OpenEBS's)
// in bytes.
func sizeBytes(q string) (int64, error) {
	for i, unit := range []string{"Ki", "Mi", "Gi", "Ti", "Pi"} {
		if v, ok := strings.CutSuffix(q, unit); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			return n << (10 * (i + 1)), err
		}
	}
	return strconv.ParseInt(q, 10, 64)
}

// volumeMount is where restores mount a dataset on its machine.
func volumeMount(ds string) string {
	return path.Join("/run/garrison/restore", strings.ReplaceAll(ds, "/", "_"))
}
