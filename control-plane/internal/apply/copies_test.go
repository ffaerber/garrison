package apply

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakePools is ZFS on several machines: their datasets and snapshots, by
// machine, as names; a copy's pipe brings the sent snapshot across.
type fakePools struct {
	have  map[string][]string // machine -> datasets and dataset@snapshot names, oldest first
	calls []string
}

func (f *fakePools) run(ctx context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
	m := NodeOf(ctx)
	call := m + ": " + name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	last := args[len(args)-1]
	switch {
	case args[0] == "list" && args[len(args)-2] == "1": // snapshots of a dataset
		var out []string
		for i, n := range f.have[m] {
			if ds, snap, ok := strings.Cut(n, "@"); ok && ds == last {
				out = append(out, fmt.Sprintf("%s@%s\t%d", ds, snap, 1000+i))
			}
		}
		return []byte(strings.Join(out, "\n")), nil
	case args[0] == "list":
		if slices.Contains(f.have[m], last) {
			return nil, nil
		}
		return nil, errors.New("does not exist")
	case args[0] == "snapshot", args[0] == "create":
		f.have[m] = append(f.have[m], last)
	case args[0] == "destroy":
		f.have[m] = slices.DeleteFunc(f.have[m], func(n string) bool {
			return n == last || strings.HasPrefix(n, last+"/") || strings.HasPrefix(n, last+"@")
		})
	}
	return nil, nil
}

func (f *fakePools) pipe(ctx context.Context, from, to string, send, recv []string) error {
	f.calls = append(f.calls, fmt.Sprintf("%s -> %s: %s | %s", from, to, strings.Join(send, " "), strings.Join(recv, " ")))
	dst := recv[len(recv)-1]
	_, snap, _ := strings.Cut(send[len(send)-1], "@")
	if !slices.Contains(f.have[to], dst) {
		f.have[to] = append(f.have[to], dst)
	}
	f.have[to] = append(f.have[to], dst+"@"+snap)
	return nil
}

func TestCopiesAreIncrementalAfterTheFirst(t *testing.T) {
	f := &fakePools{have: map[string][]string{"main": {"garrison/ns"}, "node2": {"garrison"}}}
	ctx := context.Background()
	full, err := CopyMachine(ctx, f.run, f.pipe, "main", "node2", "garrison", "20261130-010000", 2)
	if err != nil || !full {
		t.Fatalf("first: full %v, %v", full, err)
	}
	if !slices.Contains(f.calls, "node2: zfs create -p -o mountpoint=none -o canmount=off garrison/copies/main") ||
		!slices.Contains(f.calls, "main -> node2: zfs send -R garrison/ns@copy-node2-garrison-20261130-010000 | zfs receive -u -F -x mountpoint garrison/copies/main/ns") {
		t.Errorf("calls: %q", f.calls)
	}
	for _, stamp := range []string{"20261130-020000", "20261130-030000"} {
		f.calls = nil
		if full, err := CopyMachine(ctx, f.run, f.pipe, "main", "node2", "garrison", stamp, 2); err != nil || full {
			t.Fatalf("%s: full %v, %v", stamp, full, err)
		}
	}
	if !slices.Contains(f.calls, "main -> node2: zfs send -R -I @copy-node2-garrison-20261130-020000 garrison/ns@copy-node2-garrison-20261130-030000 | zfs receive -u -F -x mountpoint garrison/copies/main/ns") {
		t.Errorf("not incremental: %q", f.calls)
	}
	// Two kept on each side, the oldest gone.
	if !slices.Contains(f.calls, "main: zfs destroy -r garrison/ns@copy-node2-garrison-20261130-010000") ||
		!slices.Contains(f.calls, "node2: zfs destroy -r garrison/copies/main/ns@copy-node2-garrison-20261130-010000") {
		t.Errorf("not pruned: %q", f.calls)
	}
	if _, err := CopyMachine(ctx, f.run, f.pipe, "main", "main", "garrison", "x", 2); err == nil {
		t.Error("a copy into its own pool")
	}
}
