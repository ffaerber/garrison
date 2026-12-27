package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// cluster is a fake Kubernetes for renames: its nodes, PVs and claims, and
// what was run against it.
type cluster struct {
	nodes   map[string]node
	pvs     map[string]map[string]any
	pvcs    map[string]map[string]any // by namespace/name
	zfsOwn  map[string]string         // ZFSVolume to its owner
	ran     []string
	scripts []string
	created []map[string]any
	pods    []map[string]any // on every node, with spec.nodeName
	deleted []string         // pods, namespace/name
	lost    []string         // volumes whose data went with their claim
}

func (c *cluster) run(_ context.Context, _ []string, stdin []byte, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	c.ran = append(c.ran, line)
	switch {
	case strings.HasPrefix(line, "kubectl get nodes --output json"):
		var items []any
		for n, nd := range c.nodes {
			ready := "False"
			if nd.ready {
				ready = "True"
			}
			items = append(items, map[string]any{
				"metadata": map[string]any{"name": n, "annotations": map[string]string{RenamingAnnotation: nd.renaming}},
				"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": ready}}},
			})
		}
		return json.Marshal(map[string]any{"items": items})
	case strings.HasPrefix(line, "kubectl annotate node "):
		n := args[2]
		nd := c.nodes[n]
		nd.renaming = strings.TrimPrefix(args[4], RenamingAnnotation+"=")
		c.nodes[n] = nd
	case strings.HasPrefix(line, "kubectl get pods --namespace garrison --selector app=zfs"):
		return []byte("zfs-abc"), nil
	case strings.HasPrefix(line, "kubectl exec"):
		c.scripts = append(c.scripts, args[len(args)-1])
	case strings.HasPrefix(line, "kubectl get persistentvolumes"):
		var items []any
		for _, pv := range c.pvs {
			b, _ := json.Marshal(pv)
			var cp map[string]any
			json.Unmarshal(b, &cp)
			items = append(items, cp)
		}
		return json.Marshal(map[string]any{"items": items})
	case strings.HasPrefix(line, "kubectl get persistentvolumeclaim "):
		if pvc, ok := c.pvcs[args[4]+"/"+args[2]]; ok {
			return json.Marshal(pvc)
		}
		return nil, nil
	case strings.HasPrefix(line, "kubectl delete persistentvolumeclaim "):
		if pvc := c.pvcs[args[4]+"/"+args[2]]; pvc != nil {
			if pv := c.pvs[str(pvc, "spec", "volumeName")]; pv != nil && str(pv, "spec", "persistentVolumeReclaimPolicy") != "Retain" {
				c.lost = append(c.lost, str(pvc, "spec", "volumeName"))
			}
		}
		delete(c.pvcs, args[4]+"/"+args[2])
	case strings.HasPrefix(line, "kubectl delete persistentvolume "):
		delete(c.pvs, args[2])
	case strings.HasPrefix(line, "kubectl patch persistentvolume "):
		c.pvs[args[2]]["spec"].(map[string]any)["persistentVolumeReclaimPolicy"] = "Retain"
	case strings.HasPrefix(line, "kubectl patch zfsvolumes.zfs.openebs.io "):
		c.zfsOwn[args[2]] = strings.TrimSuffix(strings.TrimPrefix(args[len(args)-1], `{"spec":{"ownerNodeID":"`), `"}}`)
	case strings.HasPrefix(line, "kubectl create --filename -"):
		var o map[string]any
		if err := json.Unmarshal(stdin, &o); err != nil {
			return nil, err
		}
		c.created = append(c.created, o)
		m := o["metadata"].(map[string]any)
		if _, ok := o["spec"].(map[string]any)["nodeAffinity"]; ok {
			c.pvs[m["name"].(string)] = o
		} else {
			c.pvcs[m["namespace"].(string)+"/"+m["name"].(string)] = o
		}
	case strings.HasPrefix(line, "kubectl get node ") && strings.HasSuffix(line, "jsonpath={.spec.podCIDR}"):
		if _, ok := c.nodes[args[2]]; ok {
			return []byte("10.42.1.0/24"), nil
		}
		return nil, fmt.Errorf("no node %s", args[2])
	case strings.HasPrefix(line, "kubectl get pods --all-namespaces --field-selector spec.nodeName="):
		node := strings.TrimPrefix(args[4], "spec.nodeName=")
		var items []any
		for _, p := range c.pods {
			if p["spec"].(map[string]any)["nodeName"] == node {
				items = append(items, p)
			}
		}
		return json.Marshal(map[string]any{"items": items})
	case strings.HasPrefix(line, "kubectl delete pod --namespace "):
		c.deleted = append(c.deleted, args[3]+"/"+args[4])
	case strings.HasPrefix(line, "kubectl delete node "):
		delete(c.nodes, args[2])
	case strings.HasPrefix(line, "kubectl delete"):
	default:
		return nil, fmt.Errorf("unexpected: %s", line)
	}
	return nil, nil
}

func pvOn(name, node, ns, claim string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]any{"name": name, "uid": "u-" + name, "resourceVersion": "7"},
		"spec": map[string]any{
			"persistentVolumeReclaimPolicy": "Retain",
			"csi":                           map[string]any{"driver": "zfs.csi.openebs.io", "volumeHandle": name},
			"claimRef":                      map[string]any{"namespace": ns, "name": claim, "uid": "old-claim", "resourceVersion": "3"},
			"nodeAffinity": map[string]any{"required": map[string]any{"nodeSelectorTerms": []any{map[string]any{
				"matchExpressions": []any{map[string]any{"key": "openebs.io/nodeid", "operator": "In", "values": []any{node}}}}}}},
		},
		"status": map[string]any{"phase": "Bound"},
	}
}

func podOn(ns, name, node, ip string, host bool) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"name": name, "namespace": ns},
		"spec":     map[string]any{"nodeName": node, "hostNetwork": host},
		"status":   map[string]any{"podIP": ip},
	}
}

// A machine renamed in steps: told its name, waited for, then its
// volumes pointed at the new node and the old node gone.
func TestRenameMachine(t *testing.T) {
	ctx := context.Background()
	c := &cluster{
		nodes: map[string]node{"garrison-k3s": {ready: true}, "node2": {ready: true}},
		pvs: map[string]map[string]any{
			"pvc-db":    pvOn("pvc-db", "node2", "app-todo-desk", "data-db"),
			"pvc-other": pvOn("pvc-other", "garrison-k3s", "app-lab-x", "data-x"),
		},
		pvcs: map[string]map[string]any{"app-todo-desk/data-db": {
			"apiVersion": "v1", "kind": "PersistentVolumeClaim",
			"metadata": map[string]any{"name": "data-db", "namespace": "app-todo-desk", "uid": "old-claim",
				"annotations": map[string]any{"pv.kubernetes.io/bind-completed": "yes", "garrison.io/keep": "1"}},
			"spec":   map[string]any{"volumeName": "pvc-db"},
			"status": map[string]any{"phase": "Bound"},
		}},
		zfsOwn: map[string]string{"pvc-db": "node2", "pvc-other": "garrison-k3s"},
	}
	now := time.Unix(1_800_000_000, 0)

	step, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "node2", "catterick", now)
	if err != nil || step != RenameStarted || len(c.scripts) != 1 {
		t.Fatalf("first: %s %v %d", step, err, len(c.scripts))
	}
	for _, want := range []string{`from=node2 to=catterick`, `hostnamectl set-hostname "$to"`, `node-name: $to/`, "systemd-run"} {
		if !strings.Contains(c.scripts[0], want) {
			t.Errorf("the script lacks %q:\n%s", want, c.scripts[0])
		}
	}
	if c.nodes["node2"].renaming != "catterick 1800000000" {
		t.Errorf("not marked: %q", c.nodes["node2"].renaming)
	}

	// The machine restarts: not told again while it may still come back.
	if step, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "node2", "catterick", now.Add(time.Minute)); err != nil || step != RenameWaiting || len(c.scripts) != 1 {
		t.Fatalf("waiting: %s %v %d", step, err, len(c.scripts))
	}
	// Back under its new name, not ready yet.
	c.nodes["catterick"] = node{}
	if step, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "node2", "catterick", now.Add(2*time.Minute)); err != nil || step != RenameWaiting {
		t.Fatalf("not ready: %s %v", step, err)
	}
	c.nodes["catterick"] = node{ready: true}
	// Pods made on the new node before its network caught up have
	// addresses of the old node's range: they go, and only they.
	c.pods = []map[string]any{
		podOn("garrison", "node-exporter-old", "catterick", "10.42.0.190", false),
		podOn("garrison", "prometheus-ok", "catterick", "10.42.1.60", false),
		podOn("garrison", "traefik-host", "catterick", "192.168.1.5", true),
		podOn("garrison", "elsewhere", "garrison-k3s", "10.42.0.7", false),
	}
	if step, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "node2", "catterick", now.Add(3*time.Minute)); err != nil || step != RenameDone {
		t.Fatalf("done: %s %v\n%s", step, err, strings.Join(c.ran, "\n"))
	}
	if _, ok := c.nodes["node2"]; ok {
		t.Error("the old node is still there")
	}
	if c.zfsOwn["pvc-db"] != "catterick" || c.zfsOwn["pvc-other"] != "garrison-k3s" {
		t.Errorf("owners: %v", c.zfsOwn)
	}
	pv := c.pvs["pvc-db"]
	if !pinnedTo(pv, "catterick") || pinnedTo(pv, "node2") || str(pv, "metadata", "uid") != "" || pv["status"] != nil {
		t.Errorf("pv made again: %v", pv)
	}
	if ref := pv["spec"].(map[string]any)["claimRef"].(map[string]any); ref["uid"] != nil || ref["name"] != "data-db" {
		t.Errorf("claimRef: %v", ref)
	}
	pvc := c.pvcs["app-todo-desk/data-db"]
	ann := pvc["metadata"].(map[string]any)["annotations"].(map[string]any)
	if pvc == nil || str(pvc, "spec", "volumeName") != "pvc-db" || ann["pv.kubernetes.io/bind-completed"] != nil || ann["garrison.io/keep"] != "1" {
		t.Errorf("claim made again: %v", pvc)
	}
	if !pinnedTo(c.pvs["pvc-other"], "garrison-k3s") {
		t.Error("another machine's volume was touched")
	}
	ran := strings.Join(c.ran, "\n")
	for _, want := range []string{"delete pods --all-namespaces --field-selector spec.nodeName=node2 --force", "delete secret --namespace kube-system node2.node-password.k3s", "delete zfsnodes.zfs.openebs.io --namespace garrison node2"} {
		if !strings.Contains(ran, want) {
			t.Errorf("not run: %s", want)
		}
	}

	if strings.Join(c.deleted, " ") != "garrison/node-exporter-old" {
		t.Errorf("stray pods deleted: %v", c.deleted)
	}
	if !strings.Contains(c.scripts[0], "ip link delete cni0") || !strings.Contains(c.scripts[0], "rm -f /run/flannel/subnet.env") {
		t.Errorf("the script leaves the old pod network:\n%s", c.scripts[0])
	}

	// Again, as after a deployer restart: nothing more to do.
	c.ran = nil
	if step, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "node2", "catterick", now.Add(4*time.Minute)); err != nil || step != RenameDone {
		t.Fatalf("again: %s %v", step, err)
	}
	if strings.Contains(strings.Join(c.ran, "\n"), "create") {
		t.Errorf("made again twice: %v", c.ran)
	}
}

// A name another machine has is refused; a machine that never came back
// is told again after RenameWait; one that does not exist is an error.
func TestRenameRefusals(t *testing.T) {
	ctx := context.Background()
	c := &cluster{nodes: map[string]node{"a": {ready: true}, "b": {ready: true}}, pvs: map[string]map[string]any{}, pvcs: map[string]map[string]any{}, zfsOwn: map[string]string{}}
	if _, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "a", "b", time.Now()); err == nil || !strings.Contains(err.Error(), "called b already") {
		t.Errorf("taken name: %v", err)
	}
	if _, err := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "x", "y", time.Now()); err == nil || !strings.Contains(err.Error(), "no machine x") {
		t.Errorf("no machine: %v", err)
	}
	now := time.Now()
	RenameMachine(ctx, c.run, TellByZFSPod(c.run), "a", "c", now)
	if step, _ := RenameMachine(ctx, c.run, TellByZFSPod(c.run), "a", "c", now.Add(RenameWait+time.Second)); step != RenameStarted || len(c.scripts) != 2 {
		t.Errorf("told again: %s %d", step, len(c.scripts))
	}
}

// A chat's workspace, which goes with its claim, outlives the rename, and
// goes with its claim afterwards as before.
func TestRenameKeepsWorkspaces(t *testing.T) {
	pv := pvOn("pvc-chat", "a", "garrison-sandboxes", "chat-1")
	pv["spec"].(map[string]any)["persistentVolumeReclaimPolicy"] = "Delete"
	c := &cluster{pvs: map[string]map[string]any{"pvc-chat": pv}, zfsOwn: map[string]string{},
		pvcs: map[string]map[string]any{"garrison-sandboxes/chat-1": {"apiVersion": "v1", "kind": "PersistentVolumeClaim",
			"metadata": map[string]any{"name": "chat-1", "namespace": "garrison-sandboxes"}, "spec": map[string]any{"volumeName": "pvc-chat"}}}}
	if n, err := RepointVolumes(context.Background(), c.run, "a", "b"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if len(c.lost) != 0 {
		t.Errorf("lost: %v", c.lost)
	}
	if got := c.pvs["pvc-chat"]; !pinnedTo(got, "b") || str(got, "spec", "persistentVolumeReclaimPolicy") != "Delete" {
		t.Errorf("made again: %v", got)
	}
	if c.pvcs["garrison-sandboxes/chat-1"] == nil {
		t.Error("its claim is gone")
	}
}
