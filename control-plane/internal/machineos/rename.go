package machineos

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"garrison/control-plane/internal/apply"
)

// Rename gives a machine of Talos a new name (docs/nodes.md, "Names"). It runs
// in a pod of a DaemonSet, so that Kubernetes starts it again on the new node:
// on the old one it writes the name into Talos's configuration and restarts
// the machine, which comes back as a new node; there it deletes the pods still
// bound to the old one, which nothing would stop there, the deployer's among
// them. The rest, the volumes and the old node, is the deployer's then
// (apply.RenameMachine).
type Rename struct {
	From, To string
	Talos    *Talos        // of the node the pod is on
	Every    time.Duration // between two looks at the old node's pods
	restart  func(context.Context) error
}

// Run does the part of the node it is on. On the new one it goes on until ctx
// ends, as the deployer takes it away.
func (r *Rename) Run(ctx context.Context) error {
	switch r.Talos.Node {
	case r.From:
		patch, err := json.Marshal(map[string]string{"apiVersion": "v1alpha1", "kind": "HostnameConfig", "hostname": r.To})
		if err != nil {
			return err
		}
		// From the next start on: at once, Kubernetes's parts would follow
		// one by one while everything runs.
		if err := r.Talos.talosctl(ctx, "patch", "machineconfig", "--mode", "staged", "--patch", string(patch)); err != nil {
			return fmt.Errorf("Talos did not take the name: %w", err)
		}
		log.Printf("%s is called %s from its next start on, which is now", r.From, r.To)
		if r.restart != nil {
			return r.restart(ctx)
		}
		return r.Talos.Restart(ctx)
	case r.To:
		log.Printf("%s is %s now: the pods bound to the old name go", r.From, r.To)
		for {
			if err := apply.DeletePodsOf(ctx, r.Talos.Run, r.From); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(r.Every):
			}
		}
	}
	return fmt.Errorf("this is %s, neither %s nor %s", r.Talos.Node, r.From, r.To)
}
