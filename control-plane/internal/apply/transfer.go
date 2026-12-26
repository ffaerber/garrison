package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// Transferring an environment to another unit (docs/ontology.md, Research
// and development): its data stays on its machine and only changes names,
// from the old unit's to the new one's, as datasets, volumes and namespaces
// are named after both. TransferEnv stops it, renames its datasets
// (zfs rename: nothing is copied), takes its old volumes away without
// touching the data, makes its ZFSVolumes under the new names on the same
// machine, so that the new stack is placed there, and copies the passwords
// it generated into the new namespace, as its data needs them. Applying
// the new unit's stack starts it there.

// TransferEnv moves the environment env of from (the stack in its old
// unit) to to (the same stack in the new one). Nothing happens to an
// environment without volumes but the passwords; one whose data was
// renamed already (a transfer resumed) is left as it is.
func TransferEnv(ctx context.Context, run Runner, root string, from, to *stack.Stack, env string) error {
	if root == "" {
		root = render.DefaultDataRoot
	}
	oldName := render.StackName(from, env)
	shares, datasets := volumeNames(from)
	if len(shares) > 0 {
		return fmt.Errorf("%s mounts the shares %s, which stay with %s", oldName, strings.Join(shares, ", "), from.Unit)
	}
	if err := stopStack(ctx, run, oldName); err != nil {
		return err
	}
	if len(datasets) > 0 {
		if err := transferData(ctx, run, root, from, to, env, datasets); err != nil {
			return err
		}
	}
	return copyGenerated(ctx, run, from, to, env)
}

func transferData(ctx context.Context, run Runner, root string, from, to *stack.Stack, env string, datasets map[string]stack.Volume) error {
	oldName, newName := render.StackName(from, env), render.StackName(to, env)
	node, err := EnvNode(ctx, run, oldName)
	if err != nil {
		return err
	}
	if node == "" {
		node, err = EnvNode(ctx, run, newName)
		if err != nil || node != "" {
			return err // renamed already, or no data anywhere
		}
		return nil
	}
	on := WithNode(ctx, node)
	names := slices.Sorted(func(yield func(string) bool) {
		for d := range datasets {
			if !yield(d) {
				return
			}
		}
	})
	// Its data may be in several pools of the machine: renamed in each.
	roots := rootsOn(on, run, root)
	parentOf := map[string]string{} // each volume's new parent
	for _, r := range roots {
		oldParent, newParent := render.EnvParent(r, from, env), render.EnvParent(r, to, env)
		if exists(on, run, oldParent) {
			if exists(on, run, newParent) {
				return fmt.Errorf("%s has data of %s already (%s): move it away first", node, newName, newParent)
			}
			if err := EnsureDataset(on, run, "/"+path.Dir(newParent), ""); err != nil {
				return err
			}
			if _, err := run(on, nil, nil, "zfs", "rename", oldParent, newParent); err != nil {
				return err
			}
		}
		for _, d := range names {
			was, is := newParent+"/"+render.VolumeName(from, env, d), newParent+"/"+render.VolumeName(to, env, d)
			if exists(on, run, was) && !exists(on, run, is) {
				if _, err := run(on, nil, nil, "zfs", "rename", was, is); err != nil {
					return err
				}
			}
			if parentOf[d] == "" && exists(on, run, is) {
				parentOf[d] = newParent
			}
		}
	}
	// The old volumes go, their data stays: the ZFSVolume loses its
	// finalizer first, so that OpenEBS destroys nothing (its dataset is
	// renamed anyway).
	oldNS := render.Namespace(from, env)
	labels := map[string]string{render.LabelUnit: to.Unit, render.LabelApp: to.Name, render.LabelEnvironment: env, render.LabelStack: newName}
	for _, d := range names {
		vol := render.VolumeName(from, env, d)
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolumeclaim", render.DataClaim(d), "--namespace", oldNS, "--ignore-not-found", "--wait", "--timeout", "120s"); err != nil {
			return err
		}
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolume", vol, "--ignore-not-found", "--wait", "--timeout", "120s"); err != nil {
			return err
		}
		if _, err := run(ctx, nil, nil, "kubectl", "patch", "zfsvolumes.zfs.openebs.io", vol, "--namespace", ZFSVolumes,
			"--type", "merge", "--patch", `{"metadata":{"finalizers":null}}`); err != nil && !strings.Contains(err.Error(), "NotFound") {
			return err
		}
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "zfsvolumes.zfs.openebs.io", vol, "--namespace", ZFSVolumes, "--ignore-not-found", "--wait", "--timeout", "120s"); err != nil {
			return err
		}
		parent := parentOf[d]
		if parent == "" {
			parent = render.EnvParent(root, to, env)
		}
		if err := ensureZFSVolume(on, run, render.VolumeName(to, env, d), parent, node, datasets[d].Size, false, labels); err != nil {
			return err
		}
	}
	return nil
}

// copyGenerated copies the Secrets the deployer generated in the old
// namespace (a database's password; not the stored ones, which come from
// the unit's config, nor the pull secret) into the new one, which it makes.
func copyGenerated(ctx context.Context, run Runner, from, to *stack.Stack, env string) error {
	out, err := run(ctx, nil, nil, "kubectl", "get", "secrets", "--namespace", render.Namespace(from, env), "--output", "json", "--ignore-not-found")
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return err
	}
	var list struct {
		Items []struct {
			Type     string `json:"type"`
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return err
	}
	ns, err := json.Marshal(render.NamespaceObject(to, env))
	if err != nil {
		return err
	}
	if _, err := run(ctx, nil, ns, "kubectl", "apply", "--filename", "-"); err != nil {
		return err
	}
	for _, s := range list.Items {
		if s.Type != "Opaque" || s.Metadata.Labels[render.LabelStored] == "true" || s.Metadata.Name == render.PullSecret {
			continue
		}
		obj, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
			"metadata": map[string]any{"name": s.Metadata.Name, "namespace": render.Namespace(to, env)}, "data": s.Data})
		if err != nil {
			return err
		}
		// Kept if it is there already: a transfer resumed.
		if _, err := run(ctx, nil, obj, "kubectl", "create", "--filename", "-"); err != nil && !strings.Contains(err.Error(), "AlreadyExists") {
			return err
		}
	}
	return nil
}
