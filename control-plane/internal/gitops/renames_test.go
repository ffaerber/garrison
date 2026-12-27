package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/machineos"
	"garrison/control-plane/internal/stack"
)

// On Talos a rename is a DaemonSet's, which goes once the machine is back; an
// update of the system and a rename wait for each other.
func TestRenameOnTalos(t *testing.T) {
	r := newTalosRig(t, "talos: v1.15.1\n")
	rig, there, renamed := r.c.Run, "", false
	r.c.Run = func(ctx context.Context, env []string, in []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(call, "get daemonset rename"):
			return []byte(there), nil
		case strings.Contains(call, "delete namespace garrison-machine"):
			there = ""
		case strings.Contains(call, "get node tidworth"):
			return []byte("10.42.1.0/24"), nil
		case strings.Contains(call, "get pods --all-namespaces"), strings.Contains(call, "get persistentvolumes"):
			return []byte(`{"items":[]}`), nil
		}
		out, err := rig(ctx, env, in, name, args...)
		if strings.Contains(string(in), `"DaemonSet"`) {
			there = "daemonset.apps/rename"
		}
		if renamed {
			out = []byte(strings.ReplaceAll(string(out), `"catterick"`, `"tidworth"`))
		}
		return out, err
	}
	for file, content := range map[string]string{stack.RenameDir + "/tidworth.yaml": "from: catterick\nto: tidworth\n", stack.PoolsFile: "pools: [{machine: catterick}]\n"} {
		p := filepath.Join(r.dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()

	// An update goes on: the rename waits.
	if err := os.MkdirAll(filepath.Join(r.c.WorkDir, machineDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := machineos.Write(r.c.machineFile(updateFile), machineos.Update{Commit: "c0", Phase: machineos.Trying}); err != nil {
		t.Fatal(err)
	}
	r.c.renameMachines(ctx, r.dir)
	if there != "" || len(r.seen.events) != 0 {
		t.Fatalf("begun during an update: %+v", r.seen.events)
	}
	if err := os.Remove(r.c.machineFile(updateFile)); err != nil {
		t.Fatal(err)
	}

	r.c.renameMachines(ctx, r.dir)
	if there == "" || len(r.seen.events) != 1 || r.seen.events[0].Status != events.StatusRunning {
		t.Fatalf("not begun: %+v", r.seen.events)
	}
	for _, want := range []string{`"machine-rename","-from=catterick","-to=tidworth","-address=192.0.2.7","-endpoint=192.0.2.7"`, "talosctl:v1.15.0", `"os:admin"`, `"values":["catterick","tidworth"]`} {
		if !strings.Contains(r.applied, want) {
			t.Errorf("the pod lacks %s:\n%s", want, r.applied)
		}
	}
	// Meanwhile no update begins.
	r.sync(2)
	if u := r.update(t); u.Phase != "" {
		t.Errorf("an update began during the rename: %+v", u)
	}

	renamed = true
	r.c.renameMachines(ctx, r.dir)
	last := r.seen.events[len(r.seen.events)-1]
	if there != "" || last.Status != events.StatusOK || !strings.Contains(last.Detail, stack.PoolsFile) || !strings.Contains(last.Detail, "machine.yaml") {
		t.Errorf("not ended: %q, %+v", there, last)
	}
	r.sync(1)
	if u := r.update(t); u.Phase != machineos.Asked {
		t.Errorf("the update does not follow: %+v", u)
	}
}
