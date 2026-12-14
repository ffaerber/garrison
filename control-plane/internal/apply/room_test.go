package apply

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A pool of 10 GiB for apps holds volumes of 6 GiB on main: one more of
// 3 GiB fits, of 5 GiB not; another machine's volumes do not count, nor
// shrinking, nor a pool whose room cannot be read.
func TestNoOvercommit(t *testing.T) {
	const gi = int64(1 << 30)
	run := func(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		switch {
		case strings.HasPrefix(call, "kubectl get zfsvolumes.zfs.openebs.io --namespace garrison --selector !garrison.io/share"):
			return []byte(`{"items":[
 {"metadata":{"name":"a.todo.db"},"spec":{"ownerNodeID":"main","poolName":"garrison/ns/todo/stacks/a","capacity":"4294967296"}},
 {"metadata":{"name":"b.todo.db"},"spec":{"ownerNodeID":"main","poolName":"garrison/ns/todo/stacks/b","capacity":"2147483648"}},
 {"metadata":{"name":"c.lab.db"},"spec":{"ownerNodeID":"node2","poolName":"garrison/ns/lab/stacks/c","capacity":"107374182400"}}]}`), nil
		case call == "zfs get -Hp -o value used,available garrison/ns":
			return []byte("3221225472\n7516192768\n"), nil // 3 + 7 GiB
		case call == "zfs get -Hp -o value used,available hdd/ns":
			return nil, errors.New("no such pool")
		}
		return nil, nil
	}
	ctx := context.Background()
	if err := checkRoom(ctx, run, "main", map[string]planned{"new.todo.db": {Pool: "garrison", Bytes: 3 * gi}}); err != nil {
		t.Errorf("3 GiB more: %v", err)
	}
	err := checkRoom(ctx, run, "main", map[string]planned{"new.todo.db": {Pool: "garrison", Bytes: 5 * gi}})
	var no *ErrNoRoom
	if !errors.As(err, &no) || no.Would != 11*gi || no.Room != 10*gi || !strings.Contains(err.Error(), "1.0 GiB more than the 10.0 GiB") {
		t.Errorf("5 GiB more: %v", err)
	}
	if err := checkRoom(ctx, run, "main", map[string]planned{"a.todo.db": {Pool: "garrison", Bytes: 9 * gi}}); err == nil {
		t.Error("a volume grown past the room was taken")
	}
	if err := checkRoom(ctx, run, "main", map[string]planned{"a.todo.db": {Pool: "garrison", Bytes: 1 * gi}}); err != nil {
		t.Errorf("shrinking: %v", err)
	}
	if err := checkRoom(ctx, run, "main", map[string]planned{"x.todo.db": {Pool: "hdd", Bytes: 500 * gi}}); err != nil {
		t.Errorf("a pool whose room is unknown: %v", err)
	}
}
