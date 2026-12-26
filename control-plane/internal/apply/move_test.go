package apply

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/stack"
)

// machines is a fake of two machines' pools and the ZFSVolumes naming them.
type machines struct {
	ds    map[string]map[string]bool // machine -> datasets
	owner string                     // the ZFSVolume's machine
	calls []string                   // "machine: command"
}

func newMachines() *machines {
	return &machines{ds: map[string]map[string]bool{
		"main":  {"garrison/ns": true, env: true, env + "/todo.homepage.todo-db": true},
		"node2": {"garrison/ns": true},
	}, owner: "main"}
}

func (m *machines) run(ctx context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
	node := NodeOf(ctx)
	if node == "" {
		node = "main"
	}
	call := name + " " + strings.Join(args, " ")
	if name == "zfs" {
		m.calls = append(m.calls, node+": "+call)
	} else {
		m.calls = append(m.calls, call)
	}
	last := args[len(args)-1]
	pool := m.ds[node]
	switch {
	case strings.HasPrefix(call, "kubectl get zfsvolumes"):
		return []byte(fmt.Sprintf(`{"items":[{"metadata":{"name":"todo.homepage.todo-db"},"spec":{"ownerNodeID":%q}}]}`, m.owner)), nil
	case strings.HasPrefix(call, "kubectl get pods --namespace garrison --selector app=zfs"):
		return []byte("main node2"), nil
	case strings.HasPrefix(call, "kubectl patch zfsvolumes"):
		_, v, _ := strings.Cut(last, `"ownerNodeID":"`)
		m.owner = strings.TrimSuffix(v, `"}}`)
	case strings.HasPrefix(call, "zfs list"):
		if !pool[strings.Split(last, "@")[0]] {
			return nil, errors.New("does not exist")
		}
	case strings.HasPrefix(call, "zfs create -p"):
		pool[last] = true
	case strings.HasPrefix(call, "zfs destroy -r"):
		for d := range pool {
			if d == last || strings.HasPrefix(d, last+"/") {
				delete(pool, d)
			}
		}
	case strings.HasPrefix(call, "zfs rename"):
		old := args[len(args)-2]
		for d := range pool {
			if d == old || strings.HasPrefix(d, old+"/") {
				delete(pool, d)
				pool[last+strings.TrimPrefix(d, old)] = true
			}
		}
	}
	return nil, nil
}

// pipe copies the datasets below what send names, as zfs send -R and
// receive do, unless fail.
func (m *machines) pipe(fail bool) Pipe {
	return func(_ context.Context, from, to string, send, recv []string) error {
		m.calls = append(m.calls, fmt.Sprintf("pipe %s -> %s: %s | %s", from, to, strings.Join(send, " "), strings.Join(recv, " ")))
		target := recv[len(recv)-1]
		m.ds[to][target] = true // a receive that fails leaves half a copy
		if fail {
			return errors.New("connection reset")
		}
		src := strings.Split(send[len(send)-1], "@")[0]
		for d := range m.ds[from] {
			if strings.HasPrefix(d, src+"/") {
				m.ds[to][target+strings.TrimPrefix(d, src)] = true
			}
		}
		return nil
	}
}

func TestMoveEnv(t *testing.T) {
	StopTimeout = 10 * time.Second
	m, s := newMachines(), todoStack(t)
	ctx := context.Background()
	moved, err := MoveEnv(ctx, m.run, m.pipe(false), "", s, "main", "node2", "20261128-120000")
	if err != nil || !moved {
		t.Fatalf("moved %v: %v\n%s", moved, err, strings.Join(m.calls, "\n"))
	}
	// Sent while it runs; then stopped, snapshotted and only what changed
	// sent; its volume now names node2.
	early := slices.Index(m.calls, "pipe main -> node2: zfs send -R "+env+"@move-20261128-120000-early | zfs receive -u "+env)
	stop := slices.Index(m.calls, "kubectl scale deployment --all --replicas 0 --namespace app-homepage-todo")
	snap := slices.Index(m.calls, "main: zfs snapshot -r "+env+"@move-20261128-120000")
	send := slices.Index(m.calls, "pipe main -> node2: zfs send -R -I @move-20261128-120000-early "+env+"@move-20261128-120000 | zfs receive -u -F "+env)
	if early < 0 || stop < early || snap < stop || send < snap {
		t.Errorf("order:\n%s", strings.Join(m.calls, "\n"))
	}
	if !m.ds["node2"][env+"/todo.homepage.todo-db"] || m.owner != "node2" {
		t.Errorf("on node2: %v, owner %s", m.ds["node2"], m.owner)
	}
	for _, c := range []string{"kubectl delete persistentvolumeclaim data-todo-db --namespace app-homepage-todo --ignore-not-found --wait --timeout 120s",
		"kubectl delete persistentvolume todo.homepage.todo-db --ignore-not-found --wait --timeout 120s"} {
		if !slices.Contains(m.calls, c) {
			t.Errorf("not called: %s", c)
		}
	}
	// The old copy is kept on main, out of the way.
	if m.ds["main"][env] || !m.ds["main"][env+".moved-20261128-120000/todo.homepage.todo-db"] {
		t.Errorf("on main: %v", m.ds["main"])
	}
	// There already: nothing to do.
	if moved, err := MoveEnv(ctx, m.run, m.pipe(false), "", s, "main", "node2", "x"); moved || err != nil {
		t.Errorf("again: %v %v", moved, err)
	}
}

// A copy that fails changes nothing: half a copy is destroyed, the volume
// stays where it was.
func TestMoveEnvThatFails(t *testing.T) {
	StopTimeout = 10 * time.Second
	m, s := newMachines(), todoStack(t)
	moved, err := MoveEnv(context.Background(), m.run, m.pipe(true), "", s, "main", "node2", "1")
	if moved || err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("moved %v: %v", moved, err)
	}
	if m.ds["node2"][env] || m.owner != "main" || !m.ds["main"][env+"/todo.homepage.todo-db"] {
		t.Errorf("changed: node2 %v, owner %s, main %v", m.ds["node2"], m.owner, m.ds["main"])
	}
}

func TestMoveEnvRefuses(t *testing.T) {
	ctx := context.Background()
	m, s := newMachines(), todoStack(t)
	if _, err := MoveEnv(ctx, m.run, m.pipe(false), "", s, "main", "node3", "1"); err == nil || !strings.Contains(err.Error(), "no machine node3") {
		t.Errorf("an unknown machine: %v", err)
	}
	m.ds["node2"][env] = true
	if _, err := MoveEnv(ctx, m.run, m.pipe(false), "", s, "main", "node2", "1"); err == nil || !strings.Contains(err.Error(), "has data of") {
		t.Errorf("data there already: %v", err)
	}
	for _, c := range m.calls {
		if strings.Contains(c, "scale") || strings.Contains(c, "snapshot") || strings.HasPrefix(c, "pipe") {
			t.Errorf("changed something: %s", c)
		}
	}
}

// placed is a fake cluster with ZFSVolumes on machines: the environment's
// own (env) and the unit's shares (share name -> machine).
func placed(env string, shares map[string]string) Runner {
	return func(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(call, "get zfsvolumes") && strings.Contains(call, "garrison.io/share="):
			_, sh, _ := strings.Cut(call, "garrison.io/share=")
			sh = strings.Fields(sh)[0]
			if n := shares[sh]; n != "" {
				return []byte(fmt.Sprintf(`{"items":[{"metadata":{"name":"x"},"spec":{"ownerNodeID":%q}}]}`, n)), nil
			}
			return []byte(`{"items":[]}`), nil
		case strings.Contains(call, "get zfsvolumes"):
			if env != "" {
				return []byte(fmt.Sprintf(`{"items":[{"metadata":{"name":"x"},"spec":{"ownerNodeID":%q}}]}`, env)), nil
			}
			return []byte(`{"items":[]}`), nil
		case strings.Contains(call, "get zfsnodes"):
			return []byte(`{"items":[{"metadata":{"name":"roomy"},"pools":[{"name":"garrison","free":"100Gi"}]}]}`), nil
		}
		return nil, nil
	}
}

// An environment goes where its data and its shares are, and is refused,
// before anything changes, when they are on different machines.
func TestPlaceEnv(t *testing.T) {
	s, err := stack.ParseIn([]byte(`entrypoint: web
services:
  web:
    image: "files:1"
    port: 8080
    volumes:
      library: { share: media, path: /srv }
      data: { dataset: database, size: 1Gi, path: /database }
environments:
  main: {}
`), "photos", "filebrowser")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, c := range []struct {
		env    string
		shares map[string]string
		want   string
	}{
		{"", nil, "roomy"},
		{"", map[string]string{"media": "node2"}, "node2"},
		{"node2", nil, "node2"},
		{"main", map[string]string{"media": "main"}, "main"},
	} {
		if got, err := PlaceEnv(ctx, placed(c.env, c.shares), s, "main"); err != nil || got != c.want {
			t.Errorf("data on %q, shares %v: %q %v, want %q", c.env, c.shares, got, err, c.want)
		}
	}
	_, err = PlaceEnv(ctx, placed("node2", map[string]string{"media": "main"}), s, "main")
	if err == nil || !strings.Contains(err.Error(), "filebrowser.photos would mount data of more than one machine (the share media on main; its own data on node2)") {
		t.Errorf("on two machines: %v", err)
	}
}

func TestWaysOut(t *testing.T) {
	own := &ErrMachines{Env: "todo", Stack: "todo", Environment: "main", Own: "main", Shares: map[string]string{"media": "node2"}}
	if w := own.WaysOut(); !strings.Contains(w, "move it to node2 first, without the share: moves/todo.yaml with stack: todo, environment: main, to: node2") ||
		!strings.Contains(w, "leave the share out") {
		t.Errorf("own data elsewhere: %s", w)
	}
	two := &ErrMachines{Env: "dev-todo", Stack: "todo", Environment: "dev", Shares: map[string]string{"media": "node2", "models": "main", "films": "node2"}}
	if w := two.WaysOut(); !strings.Contains(w, "mount only shares of one machine (models on main; films, media on node2)") || strings.Contains(w, "moves/") {
		t.Errorf("shares on two machines: %s", w)
	}
}
