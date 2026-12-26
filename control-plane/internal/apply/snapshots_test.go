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

// zfsFake keeps datasets and their snapshots, and the containers of stacks.
type zfsFake struct {
	datasets map[string]bool
	snaps    map[string][]string // dataset -> snapshot names, oldest first
	props    map[string]string
	running  int // pods left; each kubectl get pods sees one fewer
	calls    []string
	fail     func(call string) error // an error for a call, or nil
}

func (f *zfsFake) run(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.fail != nil {
		if err := f.fail(call); err != nil {
			return nil, err
		}
	}
	last := args[len(args)-1]
	switch {
	case call == "zfs list -H -o name -t filesystem -d 1":
		// The pools with Garrison's data, as <pool>/ns.
		seen := map[string]bool{}
		var b strings.Builder
		for d := range f.datasets {
			if p, rest, ok := strings.Cut(d, "/"); ok && strings.HasPrefix(rest, "ns/") && !seen[p] {
				seen[p] = true
				fmt.Fprintf(&b, "%s\n%s/ns\n", p, p)
			}
		}
		return []byte(b.String()), nil
	case strings.HasPrefix(call, "zfs list -H -p -t snapshot"):
		var b strings.Builder
		for i, s := range f.snaps[last] {
			fmt.Fprintf(&b, "%s@%s\t%d\n", last, s, 1700000000+i)
		}
		return []byte(b.String()), nil
	case strings.HasPrefix(call, "zfs list"):
		ds, snap, ok := strings.Cut(last, "@")
		if !f.datasets[ds] || ok && !slices.Contains(f.snaps[ds], snap) {
			return nil, errors.New("does not exist")
		}
	case strings.HasPrefix(call, "zfs snapshot -r"):
		ds, snap, _ := strings.Cut(last, "@")
		for d := range f.datasets {
			if d == ds || strings.HasPrefix(d, ds+"/") {
				f.snaps[d] = append(f.snaps[d], snap)
			}
		}
	case strings.HasPrefix(call, "zfs destroy -r"):
		ds, snap, _ := strings.Cut(last, "@")
		for d := range f.datasets {
			if d == ds || strings.HasPrefix(d, ds+"/") {
				f.snaps[d] = slices.DeleteFunc(f.snaps[d], func(s string) bool { return s == snap })
			}
		}
	case strings.HasPrefix(call, "zfs set"):
		k, v, _ := strings.Cut(args[1], "=")
		f.props[last+" "+k] = v
	case strings.HasPrefix(call, "zfs get"):
		if v, ok := f.props[last+" "+args[4]]; ok {
			return []byte(v + "\n"), nil
		}
		return []byte("-\n"), nil
	case strings.HasPrefix(call, "kubectl get pods"):
		if f.running > 0 {
			f.running--
			return []byte("Failed \nRunning 2026-12-26T16:56:11Z\n"), nil
		}
		// What a restart of the machine left, beside no pod of today.
		return []byte("Failed \nSucceeded \n"), nil
	}
	return nil, nil
}

func todoStack(t *testing.T) *stack.Stack {
	s, err := stack.ParseIn([]byte(`entrypoint: web
services:
  web: { image: "todo:1", port: 8080 }
  db:
    image: postgres:19-alpine
    env: { POSTGRES_PASSWORD_FILE: /run/secrets/db }
    volumes: { data: { dataset: todo-db, size: 2Gi, path: /var/lib/postgresql } }
environments:
  main: {}
`), "homepage", "todo")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const env = "garrison/ns/homepage/stacks/todo"

func newZFS() *zfsFake {
	return &zfsFake{
		datasets: map[string]bool{env: true, env + "/todo.homepage.todo-db": true},
		snaps:    map[string][]string{},
		props:    map[string]string{},
	}
}

func TestSnapshotEnvKeepsTheNewest(t *testing.T) {
	f, s := newZFS(), todoStack(t)
	for i := range KeepDeploys + 3 {
		took, err := SnapshotEnv(context.Background(), f.run, "", s, "main", fmt.Sprintf("%s%02d", DeploySnapshot, i))
		if err != nil || !took {
			t.Fatal(took, err)
		}
	}
	got := f.snaps[env]
	if len(got) != KeepDeploys || got[0] != DeploySnapshot+"03" || f.snaps[env+"/todo.homepage.todo-db"][0] != DeploySnapshot+"03" {
		t.Errorf("snapshots = %v, children %v", got, f.snaps[env+"/todo.homepage.todo-db"])
	}
	// Sanoid's are not the deployer's to prune.
	f.snaps[env] = append([]string{"autosnap_old"}, f.snaps[env]...)
	SnapshotEnv(context.Background(), f.run, "", s, "main", DeploySnapshot+"99")
	if f.snaps[env][0] != "autosnap_old" {
		t.Errorf("pruned Sanoid's: %v", f.snaps[env])
	}
}

func TestSnapshotEnvWithoutData(t *testing.T) {
	f := &zfsFake{datasets: map[string]bool{}, snaps: map[string][]string{}}
	took, err := SnapshotEnv(context.Background(), f.run, "", todoStack(t), "dev", DeploySnapshot+"1")
	if took || err != nil {
		t.Errorf("took = %v, err = %v", took, err)
	}
}

func TestRestoreEnv(t *testing.T) {
	StopTimeout = 10 * time.Second
	f, s := newZFS(), todoStack(t)
	f.snaps[env] = []string{"deploy-1"}
	f.snaps[env+"/todo.homepage.todo-db"] = []string{"deploy-1"}
	f.running = 1
	ctx := context.Background()
	if err := RestoreEnv(ctx, f.run, "", s, "main", "deploy-1", "20261113-150405", "c0ffee"); err != nil {
		t.Fatal(err)
	}
	// The state before is kept, the services stopped before copying, and
	// the request recorded.
	if !slices.Contains(f.snaps[env+"/todo.homepage.todo-db"], RestoreSnapshot+"20261113-150405") {
		t.Errorf("no snapshot of the state before: %v", f.snaps)
	}
	scale := slices.Index(f.calls, "kubectl scale deployment --all --replicas 0 --namespace app-homepage-todo")
	// The dataset is mounted on its machine for the copy (OpenEBS mounts it
	// only into pods), and unmounted after.
	dir := "/run/garrison/restore/garrison_ns_homepage_stacks_todo_todo.homepage.todo-db"
	mount := slices.Index(f.calls, "mount -t zfs garrison/ns/homepage/stacks/todo/todo.homepage.todo-db "+dir)
	copy := slices.Index(f.calls, "rsync -aH --numeric-ids --delete "+dir+".from/ "+dir+"/")
	snap := slices.IndexFunc(f.calls, func(c string) bool {
		return strings.HasPrefix(c, "mount -t zfs -o ro ") && strings.HasSuffix(c, "@deploy-1 "+dir+".from")
	})
	umount := slices.Index(f.calls, "umount "+dir)
	if scale < 0 || mount < scale || snap < mount || copy < snap || umount < copy {
		t.Errorf("calls = %v", f.calls)
	}
	if got, err := Restored(ctx, f.run, "", s, "main"); err != nil || got != "c0ffee" {
		t.Errorf("Restored = %q", got)
	}

	// A snapshot that does not exist changes nothing.
	f.calls = nil
	if err := RestoreEnv(ctx, f.run, "", s, "main", "deploy-2", "x", "d00d"); err == nil || !strings.Contains(err.Error(), "no snapshot deploy-2") {
		t.Errorf("err = %v", err)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "zfs list") && !strings.HasPrefix(c, "kubectl get") {
			t.Errorf("changed something: %s", c)
		}
	}
}

// An environment with data on two pools: its snapshot is taken in both,
// and a restore brings each volume back in its own pool.
func TestSnapshotAndRestoreOnTwoPools(t *testing.T) {
	StopTimeout = 10 * time.Second
	s, err := stack.ParseIn([]byte(`entrypoint: web
services:
  web:
    image: "todo:1"
    port: 8080
    volumes:
      db: { dataset: todo-db, size: 2Gi }
      media: { dataset: media, size: 9Gi, class: hdd }
environments:
  main: {}
`), "homepage", "todo")
	if err != nil {
		t.Fatal(err)
	}
	hdd := "hdd/ns/homepage/stacks/todo"
	f := newZFS()
	f.datasets[hdd] = true
	f.datasets[hdd+"/todo.homepage.media"] = true
	ctx := context.Background()
	if took, err := SnapshotEnv(ctx, f.run, "", s, "main", "deploy-1"); err != nil || !took {
		t.Fatalf("%v %v", took, err)
	}
	for _, ds := range []string{env + "/todo.homepage.todo-db", hdd + "/todo.homepage.media"} {
		if !slices.Contains(f.snaps[ds], "deploy-1") {
			t.Errorf("no snapshot of %s: %v", ds, f.snaps)
		}
	}
	if err := RestoreEnv(ctx, f.run, "", s, "main", "deploy-1", "20261113-150405", "c0ffee"); err != nil {
		t.Fatal(err)
	}
	for _, ds := range []string{"garrison/ns/homepage/stacks/todo/todo.homepage.todo-db", "hdd/ns/homepage/stacks/todo/todo.homepage.media"} {
		if !slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "mount -t zfs "+ds+" ") }) {
			t.Errorf("%s not restored: %v", ds, f.calls)
		}
	}
	if !slices.Contains(f.snaps[hdd+"/todo.homepage.media"], RestoreSnapshot+"20261113-150405") {
		t.Errorf("no state before on hdd: %v", f.snaps)
	}
	if got, err := Restored(ctx, f.run, "", s, "main"); err != nil || got != "c0ffee" {
		t.Errorf("Restored = %q %v", got, err)
	}
}

// Moving an environment with data in two pools to another machine waits
// until moves know pools: nothing is copied.
func TestAMoveOfDataInTwoPoolsIsRefused(t *testing.T) {
	s := todoStack(t)
	f := newZFS()
	f.datasets["hdd/ns/homepage/stacks/todo"] = true
	run := func(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.HasPrefix(call, "kubectl get zfsvolumes"):
			return []byte(`{"items":[{"metadata":{"name":"todo.homepage.todo-db"},"spec":{"ownerNodeID":"main"}}]}`), nil
		case strings.HasPrefix(call, "kubectl get pods --namespace garrison"):
			return []byte("main node-2"), nil
		}
		return f.run(ctx, env, stdin, name, args...)
	}
	moved, err := MoveEnv(context.Background(), run, nil, "", s, "main", "node-2", "x")
	if moved || err == nil || !strings.Contains(err.Error(), "more than one pool") {
		t.Errorf("%v %v", moved, err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "zfs snapshot") || strings.HasPrefix(c, "zfs send") || strings.HasPrefix(c, "zfs create") {
			t.Errorf("did %s", c)
		}
	}
}

// Storage that does not answer is not storage without data: a snapshot
// before a deploy, or the mark of a restore, fails instead of reporting
// none, so the deployer does not deploy without one (review finding 03).
func TestStorageThatDoesNotAnswerIsNoEmptyEnvironment(t *testing.T) {
	s := todoStack(t)
	ctx := context.Background()
	for _, failing := range []string{"zfs list -H -o name -t filesystem -d 1", "zfs list -H -o name " + env} {
		f := newZFS()
		f.fail = func(call string) error {
			if call == failing {
				return errors.New("zfs: timed out")
			}
			return nil
		}
		if took, err := SnapshotEnv(ctx, f.run, "", s, "main", DeploySnapshot+"1"); err == nil || took {
			t.Errorf("%s failing: SnapshotEnv = %v, %v; want an error", failing, took, err)
		}
		if _, err := Restored(ctx, f.run, "", s, "main"); err == nil {
			t.Errorf("%s failing: Restored told", failing)
		}
	}
}

// twoVolumes is todo with a second volume, for a restore that fails
// between two copies.
func twoVolumes(t *testing.T) (*zfsFake, *stack.Stack) {
	s, err := stack.ParseIn([]byte(`entrypoint: web
services:
  web:
    image: "todo:1"
    port: 8080
    volumes: { files: { dataset: todo-files, size: 1Gi, path: /files } }
  db:
    image: postgres:19-alpine
    env: { POSTGRES_PASSWORD_FILE: /run/secrets/db }
    volumes: { data: { dataset: todo-db, size: 2Gi, path: /var/lib/postgresql } }
environments:
  main: {}
`), "homepage", "todo")
	if err != nil {
		t.Fatal(err)
	}
	f := newZFS()
	for _, d := range []string{env, env + "/todo.homepage.todo-db", env + "/todo.homepage.todo-files"} {
		f.datasets[d] = true
		f.snaps[d] = []string{"deploy-1"}
	}
	return f, s
}

// A restore whose second copy fails puts the first back as it was, and
// the second too, so the app starts on data of one time; if that fails as
// well, it is a MixedError, for the caller to leave it stopped (review
// finding 02).
func TestARestoreThatFailsPartwayIsPutBack(t *testing.T) {
	StopTimeout = 10 * time.Second
	ctx := context.Background()
	f, s := twoVolumes(t)
	dir := func(ds string) string {
		return "/run/garrison/restore/" + strings.ReplaceAll(env, "/", "_") + "_todo.homepage." + ds
	}
	f.fail = func(call string) error {
		// Its snapshot cannot be mounted: nothing is copied from it, least of
		// all an empty folder.
		if strings.HasPrefix(call, "mount") && strings.Contains(call, "todo-files@deploy-1 ") {
			return errors.New("mount: no such snapshot")
		}
		return nil
	}
	err := RestoreEnv(ctx, f.run, "", s, "main", "deploy-1", "20261113-150405", "c0ffee")
	var mixed *MixedError
	if err == nil || errors.As(err, &mixed) {
		t.Fatalf("err = %v, want a plain error", err)
	}
	for _, ds := range []string{"todo-db", "todo-files"} {
		was := "mount -t zfs -o ro " + env + "/todo.homepage." + ds + "@" + RestoreSnapshot + "20261113-150405 " + dir(ds) + ".from"
		i := slices.Index(f.calls, was)
		back := "rsync -aH --numeric-ids --delete " + dir(ds) + ".from/ " + dir(ds) + "/"
		if i < 0 || f.calls[i+1] != back {
			t.Errorf("%s not put back: %v", ds, f.calls)
		}
	}
	if _, ok := f.props[env+" "+RestoredProperty]; ok {
		t.Error("marked restored")
	}

	f, s = twoVolumes(t)
	f.fail = func(call string) error {
		if strings.HasPrefix(call, "rsync") && strings.Contains(call, "todo-files") {
			return errors.New("rsync: disk full")
		}
		return nil
	}
	err = RestoreEnv(ctx, f.run, "", s, "main", "deploy-1", "20261113-150406", "c0ffee")
	if !errors.As(err, &mixed) {
		t.Fatalf("err = %v, want a MixedError", err)
	}
}
