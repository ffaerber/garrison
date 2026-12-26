package apply

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/stack"
)

// A transfer renames the data on its machine, swaps its volumes for the
// new unit's, there, and carries the generated passwords over; run again,
// it finds it done.
func TestTransferEnv(t *testing.T) {
	StopTimeout = 10 * time.Second
	m := newMachines()
	from := todoStack(t)
	to, err := stack.ParseIn([]byte(`entrypoint: web
services:
  web: { image: "todo:1", port: 8080 }
  db:
    image: postgres:19-alpine
    env: { POSTGRES_PASSWORD_FILE: /run/secrets/db }
    volumes: { data: { dataset: todo-db, size: 2Gi, path: /var/lib/postgresql } }
environments:
  main: {}
`), "research", "todo")
	if err != nil {
		t.Fatal(err)
	}
	vols := map[string]string{"todo.homepage.todo-db": "todo.homepage"} // ZFSVolume -> its stack
	var made []string
	run := func(ctx context.Context, e []string, in []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.HasPrefix(call, "kubectl get zfsvolumes.zfs.openebs.io --namespace garrison --selector garrison.io/stack="):
			want := strings.TrimPrefix(args[len(args)-3], "garrison.io/stack=")
			var items []string
			for v, s := range vols {
				if s == want {
					items = append(items, fmt.Sprintf(`{"metadata":{"name":%q},"spec":{"ownerNodeID":"node2"}}`, v))
				}
			}
			m.calls = append(m.calls, call)
			return []byte(`{"items":[` + strings.Join(items, ",") + `]}`), nil
		case strings.HasPrefix(call, "kubectl get zfsvolumes.zfs.openebs.io "):
			m.calls = append(m.calls, call)
			if _, ok := vols[args[2]]; !ok {
				return nil, fmt.Errorf("NotFound")
			}
			return []byte("2147483648"), nil
		case strings.HasPrefix(call, "kubectl delete zfsvolumes"):
			delete(vols, args[2])
		case call == "kubectl create --filename -" && strings.Contains(string(in), `"kind":"ZFSVolume"`):
			vols["todo.research.todo-db"] = "todo.research"
			made = append(made, string(in))
		case strings.HasPrefix(call, "kubectl get secrets --namespace app-homepage-todo"):
			return []byte(`{"items":[
 {"type":"Opaque","metadata":{"name":"db-password"},"data":{"db-password":"c2VjcmV0"}},
 {"type":"Opaque","metadata":{"name":"token","labels":{"garrison.stored":"true"}},"data":{"token":"eA=="}},
 {"type":"kubernetes.io/dockerconfigjson","metadata":{"name":"registry-pull"},"data":{}}]}`), nil
		case call == "kubectl create --filename -":
			made = append(made, string(in))
		}
		return m.run(WithNode(ctx, nodeOr(ctx, "node2")), e, in, name, args...)
	}
	// The data is on node2.
	m.ds["node2"] = map[string]bool{"garrison/ns": true, env: true, env + "/todo.homepage.todo-db": true}
	delete(m.ds["main"], env)
	delete(m.ds["main"], env+"/todo.homepage.todo-db")
	ctx := context.Background()
	if err := TransferEnv(ctx, run, "", from, to, "main"); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(m.calls, "\n"))
	}
	const there = "garrison/ns/research/stacks/todo"
	if !m.ds["node2"][there+"/todo.research.todo-db"] || m.ds["node2"][env] {
		t.Errorf("node2: %v", m.ds["node2"])
	}
	stop := slices.Index(m.calls, "kubectl scale deployment --all --replicas 0 --namespace app-homepage-todo")
	rename := slices.Index(m.calls, "node2: zfs rename "+env+" "+there)
	// The pods a restart left over hold the claim until they are deleted.
	ended := slices.Index(m.calls, "kubectl delete pods --field-selector status.phase=Failed --namespace app-homepage-todo --ignore-not-found --wait --timeout 120s")
	claim := slices.IndexFunc(m.calls, func(c string) bool { return strings.HasPrefix(c, "kubectl delete persistentvolumeclaim ") })
	if ended < stop || claim < ended {
		t.Errorf("the ended pods go before the claim:\n%s", strings.Join(m.calls, "\n"))
	}
	if stop < 0 || rename < stop {
		t.Errorf("order:\n%s", strings.Join(m.calls, "\n"))
	}
	for _, c := range []string{"kubectl delete persistentvolumeclaim data-todo-db --namespace app-homepage-todo --ignore-not-found --wait --timeout 120s",
		`kubectl patch zfsvolumes.zfs.openebs.io todo.homepage.todo-db --namespace garrison --type merge --patch {"metadata":{"finalizers":null}}`} {
		if !slices.Contains(m.calls, c) {
			t.Errorf("not called: %s", c)
		}
	}
	if _, ok := vols["todo.homepage.todo-db"]; ok || vols["todo.research.todo-db"] != "todo.research" {
		t.Errorf("volumes: %v", vols)
	}
	all := strings.Join(made, "\n")
	if !strings.Contains(all, `"ownerNodeID":"node2"`) || !strings.Contains(all, `"poolName":"`+there+`"`) {
		t.Errorf("the new volume:\n%s", all)
	}
	if !strings.Contains(all, `"name":"db-password","namespace":"app-research-todo"`) || strings.Contains(all, `"token"`) || strings.Contains(all, "registry-pull") {
		t.Errorf("the passwords:\n%s", all)
	}
	// Again: done already, nothing renamed.
	m.calls = nil
	if err := TransferEnv(ctx, run, "", from, to, "main"); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.calls {
		if strings.Contains(c, "zfs rename") {
			t.Errorf("again: %s", c)
		}
	}
}

func nodeOr(ctx context.Context, def string) string {
	if n := NodeOf(ctx); n != "" {
		return n
	}
	return def
}
