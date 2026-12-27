package gitops

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/machineos"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// renameMachines carries out garrison/config's rename requests,
// machines/renames/*.yaml: each sync takes each one a step on
// (apply.RenameMachine) until the machine has its new name. The feed
// records its start, its end and what went wrong, each once.
func (c *Config) renameMachines(ctx context.Context, cfgDir string) {
	files, _ := filepath.Glob(filepath.Join(cfgDir, stack.RenameDir, "*.yaml"))
	for _, file := range files {
		rel := stack.RenameDir + "/" + filepath.Base(file)
		data, err := os.ReadFile(file)
		var r *stack.Rename
		if err == nil {
			r, err = stack.ParseRename(data)
		}
		id, _ := c.git(ctx, "-C", cfgDir, "log", "-1", "--format=%H", "--", rel)
		key := "rename:" + rel + "@" + id
		if c.renamed[key] {
			continue
		}
		ev := events.Event{Kind: events.KindRename, Unit: c.Org, Commit: id, Key: key}
		if err != nil {
			c.renameFailed(ctx, ev, key, fmt.Errorf("%s/config/%s: %w", c.Org, rel, err))
			continue
		}
		tell := apply.TellByZFSPod(c.Run)
		if c.Host == apply.HostTalos {
			if u, err := machineos.Read(c.machineFile(updateFile)); err == nil && u.Phase != "" && !u.Over() {
				continue // its system is being updated: afterwards
			}
			tell = c.tellTalos
		}
		step, err := apply.RenameMachine(ctx, c.Run, tell, r.From, r.To, time.Now())
		if err == nil && step == apply.RenameDone && c.Host == apply.HostTalos {
			err = c.endRename(ctx)
		}
		if err != nil {
			ev.Title = fmt.Sprintf("%s was not renamed %s", r.From, r.To)
			c.renameFailed(ctx, ev, key, err)
			continue
		}
		switch step {
		case apply.RenameStarted:
			log.Printf("machines: renaming %s to %s, as %s asks", r.From, r.To, rel)
			ev.Status = events.StatusRunning
			ev.Title = fmt.Sprintf("renaming the machine %s to %s, as %s asks: what runs there stops for a minute or two", r.From, r.To, rel)
			c.record(ctx, ev)
		case apply.RenameDone:
			log.Printf("machines: %s is %s now", r.From, r.To)
			if c.renamed == nil {
				c.renamed = map[string]bool{}
			}
			c.renamed[key] = true
			ev.Status = events.StatusOK
			ev.Title = fmt.Sprintf("renamed the machine %s to %s", r.From, r.To)
			var details []string
			for _, f := range []string{stack.CopiesFile, stack.PoolsFile} {
				if b, err := os.ReadFile(filepath.Join(cfgDir, f)); err == nil && strings.Contains(string(b), r.From) {
					details = append(details, fmt.Sprintf("%s still names %s: change it to %s.", f, r.From, r.To))
				}
			}
			if c.Host == apply.HostTalos {
				details = append(details, fmt.Sprintf("So does the file machine.yaml among the machine's keys, which you keep: change its hostname to %s there, should you ever set the machine up from it again.", r.To))
			}
			ev.Detail = strings.Join(details, "\n\n")
			c.record(ctx, ev)
		}
	}
}

const renameSet = "rename" // the DaemonSet that renames a machine of Talos

// tellTalos has the machine renamed by a pod of a DaemonSet
// (machineos.Rename): the deployer goes down with the machine, and so does
// everything bound to the old node. Kubernetes makes the DaemonSet's pod on
// the new node by itself, where it frees the others from the old one.
func (c *Config) tellTalos(ctx context.Context, from, to string) error {
	n, address, err := c.nodeBy(ctx, "--field-selector", "metadata.name="+from)
	if err != nil {
		return err
	}
	// Talos lets pods in only at the main machine, which passes it on.
	_, main, err := c.node(ctx)
	if err != nil {
		return err
	}
	if n.Talos == "" {
		return fmt.Errorf("the version of its Talos is not known: it says %q", n.System)
	}
	image, err := c.machineRights(ctx, renameSet, []map[string]any{
		{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"get", "list", "watch", "delete"}}}, nil)
	if err != nil {
		return err
	}
	labels := map[string]string{"app": renameSet}
	return c.applyJSON(ctx, map[string]any{
		"apiVersion": "apps/v1", "kind": "DaemonSet",
		"metadata": map[string]any{"name": renameSet, "namespace": machineos.Namespace},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{"metadata": map[string]any{"labels": labels}, "spec": map[string]any{
				"priorityClassName": "system-node-critical", "serviceAccountName": renameSet, "enableServiceLinks": false, "terminationGracePeriodSeconds": 2,
				"affinity": map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
					"nodeSelectorTerms": []map[string]any{{"matchExpressions": []map[string]any{
						{"key": "kubernetes.io/hostname", "operator": "In", "values": []string{from, to}}}}}}}},
				// The machine's own network, which is there before the pods'.
				"hostNetwork": true, "dnsPolicy": "ClusterFirstWithHostNet",
				"imagePullSecrets": []map[string]string{{"name": render.PullSecret}},
				"tolerations":      []map[string]string{{"operator": "Exists"}},
				"containers": []map[string]any{{
					"name": "rename", "image": image, "imagePullPolicy": "IfNotPresent",
					"args": []string{"machine-rename", "-from=" + from, "-to=" + to, "-address=" + address, "-endpoint=" + main},
					"env": []map[string]any{{"name": "TALOSCONFIG", "value": "/talos/config"},
						{"name": "NODE_NAME", "valueFrom": map[string]any{"fieldRef": map[string]string{"fieldPath": "spec.nodeName"}}}},
					// The kernel's restart, should Talos not do it.
					"securityContext": map[string]any{"privileged": true},
					"volumeMounts": []map[string]any{
						{"name": "talos", "mountPath": "/talos", "readOnly": true}, {"name": "talosctl", "mountPath": "/talosctl", "readOnly": true}},
				}},
				"volumes": []map[string]any{
					{"name": "talos", "secret": map[string]any{"secretName": "talos"}},
					{"name": "talosctl", "image": map[string]string{"reference": "ghcr.io/siderolabs/talosctl:" + n.Talos, "pullPolicy": "IfNotPresent"}},
				},
			}},
		},
	})
}

// renaming tells whether a rename of a machine of Talos goes on.
func (c *Config) renaming(ctx context.Context) (bool, error) {
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "daemonset", renameSet, "--namespace", machineos.Namespace, "--ignore-not-found", "--output", "name")
	return strings.TrimSpace(string(out)) != "", err
}

// endRename takes away what tellTalos made, if it is there: every start of
// the deployer sees the renames of before as done.
func (c *Config) endRename(ctx context.Context) error {
	if renaming, err := c.renaming(ctx); err != nil || !renaming {
		return err
	}
	return c.endUpdate(ctx)
}

// renameFailed records a rename's failure in the feed once per reason.
func (c *Config) renameFailed(ctx context.Context, ev events.Event, key string, err error) {
	log.Printf("machines: %v", err)
	if c.renameErr == nil {
		c.renameErr = map[string]string{}
	}
	if c.renameErr[key] == err.Error() {
		return
	}
	c.renameErr[key] = err.Error()
	ev.Status, ev.Detail = events.StatusFailed, err.Error()
	if ev.Title == "" {
		ev.Title = "a rename of a machine could not be read"
	}
	ev.Key = key + ":failed"
	c.record(ctx, ev)
}
