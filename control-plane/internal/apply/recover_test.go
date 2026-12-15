package apply

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// recovering is the machines fake with main gone (or up, if mainUp), and
// node2 holding a copy of main's data with two snapshots.
func recovering(m *machines, mainUp bool) Runner {
	copied := "garrison/copies/main/ns/" + strings.TrimPrefix(env, "garrison/ns/")
	m.ds["node2"]["garrison/copies/main/ns"] = true
	m.ds["node2"][copied] = true
	m.ds["node2"][copied+"/todo.homepage.todo-db"] = true
	return func(ctx context.Context, e []string, in []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.HasPrefix(call, "kubectl get node main"):
			if mainUp {
				return []byte("True"), nil
			}
			return []byte("Unknown"), nil
		case strings.HasPrefix(call, "zfs list -H -o name -t filesystem -d 1"):
			return []byte("garrison\ngarrison/ns\ngarrison/copies\n"), nil
		case strings.HasPrefix(call, "zfs list -H -t snapshot") && strings.HasSuffix(call, copied):
			return []byte(copied + "@copy-node2-garrison-20261213-230000\n" + copied + "@copy-node2-garrison-20261214-030000\n"), nil
		}
		return m.run(ctx, e, in, name, args...)
	}
}

// With main gone, todo's data comes back on node2 from the newest
// snapshot of its copy there; the copy stays; its volume names node2.
func TestRecoverEnv(t *testing.T) {
	m, s := newMachines(), todoStack(t)
	snap, ok, err := RecoverEnv(context.Background(), recovering(m, false), m.pipe(false), "", s, "main", "node2")
	if err != nil || !ok || snap != "copy-node2-garrison-20261214-030000" {
		t.Fatalf("%s %v %v\n%s", snap, ok, err, strings.Join(m.calls, "\n"))
	}
	want := "pipe node2 -> node2: zfs send -R garrison/copies/main/ns/" + strings.TrimPrefix(env, "garrison/ns/") + "@copy-node2-garrison-20261214-030000 | zfs receive -u " + env
	if !slices.Contains(m.calls, want) {
		t.Errorf("no %q in:\n%s", want, strings.Join(m.calls, "\n"))
	}
	if legacy := "node2: zfs set mountpoint=legacy " + env + "/todo.homepage.todo-db"; !slices.Contains(m.calls, legacy) {
		t.Errorf("no %q, so OpenEBS does not mount it into the pods:\n%s", legacy, strings.Join(m.calls, "\n"))
	}
	if !m.ds["node2"][env+"/todo.homepage.todo-db"] || m.owner != "node2" {
		t.Errorf("on node2: %v, owner %s", m.ds["node2"], m.owner)
	}
	if !m.ds["node2"]["garrison/copies/main/ns/"+strings.TrimPrefix(env, "garrison/ns/")+"/todo.homepage.todo-db"] {
		t.Error("the copy is gone")
	}
	if !slices.Contains(m.calls, "kubectl delete pods --all --namespace app-homepage-todo --force --grace-period 0 --ignore-not-found") {
		t.Errorf("its pods on the machine that is gone are not deleted:\n%s", strings.Join(m.calls, "\n"))
	}
}

// While its machine is up, a move takes the live data: refused. Without a
// copy on the machine asked for: refused, saying so.
func TestRecoverEnvRefused(t *testing.T) {
	m, s := newMachines(), todoStack(t)
	if _, ok, err := RecoverEnv(context.Background(), recovering(m, true), m.pipe(false), "", s, "main", "node2"); ok || err == nil || !strings.Contains(err.Error(), "move it instead") {
		t.Errorf("main up: %v %v", ok, err)
	}
	m = newMachines()
	run := func(ctx context.Context, e []string, in []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		if strings.HasPrefix(call, "zfs list -H -o name -t filesystem -d 1") {
			return []byte("garrison\ngarrison/ns\n"), nil
		}
		return m.run(ctx, e, in, name, args...)
	}
	if _, ok, err := RecoverEnv(context.Background(), run, m.pipe(false), "", s, "main", "node2"); ok || err == nil || !strings.Contains(err.Error(), "keeps no copy") {
		t.Errorf("no copy: %v %v", ok, err)
	}
	if m.owner != "main" {
		t.Errorf("the volume moved: %s", m.owner)
	}
}
