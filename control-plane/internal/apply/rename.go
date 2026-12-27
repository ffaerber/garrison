package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Renaming a machine (docs/nodes.md, "Names"): Kubernetes cannot rename a
// node, so the machine leaves under its old name and comes back under the
// new one. The deployer tells the machine its new name (Teller): on Ubuntu
// through its zfs pod, its host name and k3s's node-name, then k3s restarts
// and registers it as a new node; on Talos through Talos, and the machine
// restarts (machineos.Rename). Its pods stop. Once the new node is ready, every
// volume on the machine is pointed at it: its ZFSVolume names the new
// owner, and its PersistentVolume, whose machine cannot change, and its
// claim are made again, bound as before, over the same dataset (with the
// reclaim policy Retain deleting them keeps the data). Then the old
// node goes, with what k3s and OpenEBS kept of it, and the pods start on
// the new one.
//
// A rename is a few steps apart in time, so RenameMachine does the next
// one each time it is called, from what the cluster shows, and a deployer
// restarted meanwhile (renaming the main machine restarts it) goes on.

// RenameStep is how far a rename is.
type RenameStep string

const (
	RenameStarted RenameStep = "started" // the machine was told its new name and restarts k3s
	RenameWaiting RenameStep = "waiting" // it has not come back under its new name yet
	RenameDone    RenameStep = "done"
)

// RenamingAnnotation marks the old node while it renames itself: the new
// name and when it was told, "<to> <unix seconds>".
const RenamingAnnotation = "garrison.io/renaming"

// RenameWait is how long a machine has to come back under its new name
// before it is told again.
const RenameWait = 10 * time.Minute

// node is what a rename needs of a Kubernetes node.
type node struct {
	ready    bool
	renaming string // RenamingAnnotation
}

// nodes lists the cluster's nodes by name.
func nodes(ctx context.Context, run Runner) (map[string]node, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "nodes", "--output", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Name        string            `json:"name"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("kubectl get nodes: %w", err)
	}
	m := map[string]node{}
	for _, n := range l.Items {
		var nd node
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				nd.ready = true
			}
		}
		nd.renaming = n.Metadata.Annotations[RenamingAnnotation]
		m[n.Metadata.Name] = nd
	}
	return m, nil
}

// Teller tells the machine from that it is called to from now on, and has it
// come back as such.
type Teller func(ctx context.Context, from, to string) error

// TellByZFSPod is the Teller of a machine with Ubuntu and k3s.
func TellByZFSPod(run Runner) Teller {
	return func(ctx context.Context, from, to string) error {
		pod, err := zfsPod(ctx, run, from)
		if err != nil {
			return err
		}
		_, err = run(ctx, nil, nil, "kubectl", "exec", "--namespace", "garrison", pod, "--",
			"nsenter", "-t", "1", "-m", "-u", "-i", "-n", "-p", "--", "sh", "-c", renameScript(from, to))
		return err
	}
}

// RenameMachine takes the rename of the machine from to to one step on.
func RenameMachine(ctx context.Context, run Runner, tell Teller, from, to string, now time.Time) (RenameStep, error) {
	ns, err := nodes(ctx, run)
	if err != nil {
		return "", err
	}
	old, hasFrom := ns[from]
	renamed, hasTo := ns[to]
	switch {
	case !hasFrom && !hasTo:
		return "", fmt.Errorf("there is no machine %s", from)
	case !hasFrom:
		// Renamed: what an interrupted rename left is finished.
		if _, err := RepointVolumes(ctx, run, from, to); err != nil {
			return "", err
		}
		if _, err := StrayPods(ctx, run, to); err != nil {
			return "", err
		}
		return RenameDone, forgetNode(ctx, run, from)
	case !hasTo:
		if name, at, ok := strings.Cut(old.renaming, " "); ok && name == to {
			if t, err := strconv.ParseInt(at, 10, 64); err == nil && now.Sub(time.Unix(t, 0)) < RenameWait {
				return RenameWaiting, nil
			}
		}
		if _, err := run(ctx, nil, nil, "kubectl", "annotate", "node", from, "--overwrite",
			fmt.Sprintf("%s=%s %d", RenamingAnnotation, to, now.Unix())); err != nil {
			return "", err
		}
		if err := tell(ctx, from, to); err != nil {
			return "", fmt.Errorf("telling %s its new name: %w", from, err)
		}
		return RenameStarted, nil
	}
	// Both: the machine is back under its new name, or another machine
	// has that name already.
	if name, _, _ := strings.Cut(old.renaming, " "); name != to {
		return "", fmt.Errorf("another machine is called %s already", to)
	}
	if !renamed.ready {
		return RenameWaiting, nil
	}
	// The pods bound to the old name go at once (they would wait for the
	// node's eviction, minutes); their controllers make them again.
	if err := DeletePodsOf(ctx, run, from); err != nil {
		return "", err
	}
	if _, err := RepointVolumes(ctx, run, from, to); err != nil {
		return "", err
	}
	if _, err := StrayPods(ctx, run, to); err != nil {
		return "", err
	}
	if _, err := run(ctx, nil, nil, "kubectl", "delete", "node", from, "--ignore-not-found"); err != nil {
		return "", err
	}
	return RenameDone, forgetNode(ctx, run, from)
}

// DeletePodsOf deletes the pods bound to the node name, without waiting for
// it to stop them.
func DeletePodsOf(ctx context.Context, run Runner, name string) error {
	_, err := run(ctx, nil, nil, "kubectl", "delete", "pods", "--all-namespaces", "--field-selector", "spec.nodeName="+name,
		"--force", "--grace-period=0", "--ignore-not-found")
	return err
}

// StrayPods deletes the pods on the node name whose address is not in the
// node's range of pod addresses, and says how many. A machine renamed
// starts as a new node with a new range, but pods made before its network
// had caught up got addresses of the old one, which nothing routes to: a
// node-exporter so made was scraped at a dead address, and the Storage page
// showed no pools. Their controllers make them again, rightly addressed.
// Pods on the host's network are left alone.
func StrayPods(ctx context.Context, run Runner, name string) (int, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "node", name, "--output", "jsonpath={.spec.podCIDR}")
	if err != nil {
		return 0, err
	}
	_, cidr, err := net.ParseCIDR(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, nil // no range yet: nothing to compare with
	}
	out, err = run(ctx, nil, nil, "kubectl", "get", "pods", "--all-namespaces", "--field-selector", "spec.nodeName="+name, "--output", "json")
	if err != nil {
		return 0, err
	}
	var l struct {
		Items []struct {
			Metadata struct{ Name, Namespace string } `json:"metadata"`
			Spec     struct {
				HostNetwork bool `json:"hostNetwork"`
			} `json:"spec"`
			Status struct {
				PodIP string `json:"podIP"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return 0, fmt.Errorf("kubectl get pods: %w", err)
	}
	n := 0
	for _, p := range l.Items {
		ip := net.ParseIP(p.Status.PodIP)
		if p.Spec.HostNetwork || ip == nil || cidr.Contains(ip) {
			continue
		}
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "pod", "--namespace", p.Metadata.Namespace, p.Metadata.Name, "--wait=false"); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// forgetNode deletes what k3s and OpenEBS keep of a node that is gone: its
// node password and its ZFSNode.
func forgetNode(ctx context.Context, run Runner, name string) error {
	var errs []error
	if _, err := run(ctx, nil, nil, "kubectl", "delete", "secret", "--namespace", "kube-system", name+".node-password.k3s", "--ignore-not-found"); err != nil {
		errs = append(errs, err)
	}
	if _, err := run(ctx, nil, nil, "kubectl", "delete", "zfsnodes.zfs.openebs.io", "--namespace", ZFSVolumes, name, "--ignore-not-found"); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// renameScript is what the machine from runs, in the host's namespaces, to
// be called to: its host name, /etc/hosts and k3s's node-name; then k3s
// restarts, a few seconds later and apart from the zfs pod, which stops
// with it. On the main machine, k3s's server, it
// also deletes the pods bound to the old name once the new one is there,
// as the deployer, one of them, is stopped until then.
func renameScript(from, to string) string {
	return fmt.Sprintf(`set -e
from=%[1]s to=%[2]s
hostnamectl set-hostname "$to"
if grep -q '^127\.0\.1\.1[[:space:]]' /etc/hosts; then
  sed -i -E "s/^127\.0\.1\.1[[:space:]].*/127.0.1.1 $to/" /etc/hosts
else
  printf '127.0.1.1 %%s\n' "$to" >> /etc/hosts
fi
sed -i "s/^node-name: .*/node-name: $to/" /etc/rancher/k3s/config.yaml
unit=k3s-agent
systemctl is-enabled --quiet k3s 2>/dev/null && unit=k3s
cat > /run/garrison-rename.sh <<EOF
systemctl stop $unit
# The old node's pod network: k3s makes it again for the new node's range;
# left, pods started before it had were given old addresses (StrayPods).
rm -f /run/flannel/subnet.env
ip link delete cni0 2>/dev/null || true
ip link delete flannel.1 2>/dev/null || true
rm -rf /var/lib/cni/networks/cbr0
systemctl start $unit
if [ $unit = k3s ]; then
  for i in \$(seq 120); do k3s kubectl get node $to >/dev/null 2>&1 && break; sleep 5; done
  k3s kubectl delete pods --all-namespaces --field-selector spec.nodeName=$from --force --grace-period=0 --ignore-not-found
fi
EOF
systemd-run --quiet --collect --unit "garrison-rename-$(date +%%s)" --on-active=3 sh /run/garrison-rename.sh
`, from, to)
}

// RepointVolumes points every PersistentVolume pinned to the machine from
// at to, with its ZFSVolume and its claim, and says how many. The
// ZFSVolume changes first: should the rest fail between deleting and
// making again, the deployer's next apply makes an app's PV and claim
// from it again, on the right machine.
func RepointVolumes(ctx context.Context, run Runner, from, to string) (int, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "persistentvolumes", "--output", "json")
	if err != nil {
		return 0, err
	}
	var l struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return 0, fmt.Errorf("kubectl get persistentvolumes: %w", err)
	}
	n := 0
	var errs []error
	for _, pv := range l.Items {
		if !pinnedTo(pv, from) {
			continue
		}
		if err := repoint(ctx, run, pv, from, to); err != nil {
			errs = append(errs, fmt.Errorf("volume %s: %w", str(pv, "metadata", "name"), err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// repoint makes one PV and its claim again for the machine to.
func repoint(ctx context.Context, run Runner, pv map[string]any, from, to string) error {
	name := str(pv, "metadata", "name")
	if h := str(pv, "spec", "csi", "volumeHandle"); h != "" {
		if _, err := run(ctx, nil, nil, "kubectl", "patch", "zfsvolumes.zfs.openebs.io", h, "--namespace", ZFSVolumes,
			"--type", "merge", "--patch", `{"spec":{"ownerNodeID":"`+to+`"}}`); err != nil && !strings.Contains(err.Error(), "NotFound") {
			return err
		}
	}
	// A chat's workspace (local-path) goes with its claim: its volume is kept
	// until it is made again, with its own policy.
	if str(pv, "spec", "persistentVolumeReclaimPolicy") != "Retain" {
		if _, err := run(ctx, nil, nil, "kubectl", "patch", "persistentvolume", name,
			"--type", "merge", "--patch", `{"spec":{"persistentVolumeReclaimPolicy":"Retain"}}`); err != nil {
			return err
		}
	}
	var pvc map[string]any
	ns, claim := str(pv, "spec", "claimRef", "namespace"), str(pv, "spec", "claimRef", "name")
	if claim != "" {
		out, err := run(ctx, nil, nil, "kubectl", "get", "persistentvolumeclaim", claim, "--namespace", ns, "--output", "json", "--ignore-not-found")
		if err != nil {
			return err
		}
		if len(strings.TrimSpace(string(out))) > 0 {
			if err := json.Unmarshal(out, &pvc); err != nil {
				return fmt.Errorf("its claim: %w", err)
			}
		}
	}
	if pvc != nil {
		if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolumeclaim", claim, "--namespace", ns, "--wait", "--timeout", "120s"); err != nil {
			return err
		}
	}
	if _, err := run(ctx, nil, nil, "kubectl", "delete", "persistentvolume", name, "--wait", "--timeout", "120s"); err != nil {
		return err
	}
	clean(pv)
	if ref, ok := pv["spec"].(map[string]any)["claimRef"].(map[string]any); ok {
		// Bound again to the claim by its name: the new claim has a new uid.
		for k := range ref {
			if k != "namespace" && k != "name" && k != "kind" && k != "apiVersion" {
				delete(ref, k)
			}
		}
	}
	replaceNode(pv, from, to)
	if err := create(ctx, run, pv); err != nil {
		return fmt.Errorf("making it again: %w", err)
	}
	if pvc != nil {
		clean(pvc)
		if a, ok := pvc["metadata"].(map[string]any)["annotations"].(map[string]any); ok {
			for _, k := range []string{"pv.kubernetes.io/bind-completed", "pv.kubernetes.io/bound-by-controller", "volume.kubernetes.io/selected-node"} {
				delete(a, k)
			}
		}
		if err := create(ctx, run, pvc); err != nil {
			return fmt.Errorf("making its claim again: %w", err)
		}
	}
	return nil
}

// pinnedTo is whether a PV may only be on the machine name.
func pinnedTo(pv map[string]any, name string) bool {
	found := false
	walkValues(pv, func(values []any) {
		for _, v := range values {
			if v == name {
				found = true
			}
		}
	})
	return found
}

// replaceNode puts to for from in a PV's node affinity.
func replaceNode(pv map[string]any, from, to string) {
	walkValues(pv, func(values []any) {
		for i, v := range values {
			if v == from {
				values[i] = to
			}
		}
	})
}

// walkValues calls f with the values of each match expression of a PV's
// node affinity.
func walkValues(pv map[string]any, f func([]any)) {
	spec, _ := pv["spec"].(map[string]any)
	aff, _ := spec["nodeAffinity"].(map[string]any)
	req, _ := aff["required"].(map[string]any)
	terms, _ := req["nodeSelectorTerms"].([]any)
	for _, t := range terms {
		tm, _ := t.(map[string]any)
		exprs, _ := tm["matchExpressions"].([]any)
		for _, e := range exprs {
			em, _ := e.(map[string]any)
			if v, ok := em["values"].([]any); ok {
				f(v)
			}
		}
	}
}

// clean drops what the API server sets on an object, for creating it anew.
func clean(o map[string]any) {
	delete(o, "status")
	if m, ok := o["metadata"].(map[string]any); ok {
		for _, k := range []string{"uid", "resourceVersion", "creationTimestamp", "managedFields", "deletionTimestamp", "deletionGracePeriodSeconds"} {
			delete(m, k)
		}
	}
}

// create makes an object from its JSON.
func create(ctx context.Context, run Runner, o map[string]any) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = run(ctx, nil, b, "kubectl", "create", "--filename", "-")
	return err
}

// str is the string at a path of nested objects, or "".
func str(o map[string]any, path ...string) string {
	var cur any = o
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[p]
	}
	s, _ := cur.(string)
	return s
}
