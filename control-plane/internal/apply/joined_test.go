package apply

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJoiningMachines(t *testing.T) {
	run := func(_ context.Context, _ []string, _ []byte, _ string, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "get nodes") {
			return []byte(`{"items":[
				{"metadata":{"name":"aldershot","annotations":{"garrison.io/pool-disk":"system"}}},
				{"metadata":{"name":"tidworth","annotations":{"garrison.io/pool-disk":"ata-B"}}},
				{"metadata":{"name":"colchester","annotations":{"garrison.io/pool-disk":"ata-C","garrison.io/joined":"yes"}}},
				{"metadata":{"name":"old","annotations":{}}}]}`), nil
		}
		if strings.Contains(line, "spec.nodeName=tidworth") {
			return []byte("False"), nil // its zfs pod is not ready
		}
		return []byte("True"), nil
	}
	got, err := JoiningMachines(context.Background(), run)
	if err != nil || len(got) != 1 || got[0] != (Joining{"aldershot", "system"}) {
		t.Errorf("%v %v", got, err)
	}
}

// The script on a made-up machine: zpool and zfs write down what they are
// asked, and know the pool once it is made.
func TestJoinPool(t *testing.T) {
	dir := t.TempDir()
	put := func(name, content string, mode os.FileMode) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	put("bin/zpool", `#!/bin/sh
echo "zpool $*" >> $LOG
case $* in
  "list -Hp -o size garrison") echo 100000000000 ;;
  list*) [ -e $LOG.made ] ;;
  create*) touch $LOG.made ;;
esac`, 0o755)
	put("bin/zfs", `#!/bin/sh
echo "zfs $*" >> $LOG
case $1 in list) grep -q "zfs create.* $2$" $LOG ;; esac`, 0o755)
	put("bin/lsblk", "#!/bin/sh\necho disk\ncase $3 in *full) echo part1 ;; esac", 0o755)
	put("bin/blkid", "#!/bin/sh\nexit 2", 0o755)
	put("disk/by-partlabel/r-pool", "", 0o644)
	put("disk/by-id/ata-empty", "", 0o644)
	put("disk/by-id/ata-full", "", 0o644)
	log := filepath.Join(dir, "log")
	run := func(ctx context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		if NodeOf(ctx) != "aldershot" {
			t.Errorf("on %q", NodeOf(ctx))
		}
		c := exec.Command(name, args...)
		c.Env = []string{"PATH=" + dir + "/bin:/usr/bin:/bin", "LOG=" + log, "DISKS=" + dir + "/disk"}
		return c.Output()
	}
	reset := func() { os.Remove(log); os.Remove(log + ".made") }
	for disk, dev := range map[string]string{"system": "by-partlabel/r-pool", "empty": "by-id/ata-empty"} {
		reset()
		j := Joining{"aldershot", disk}
		if made, err := JoinPool(context.Background(), run, j, "/var/garrison"); !made || err != nil {
			t.Fatalf("%s: %v %v", disk, made, err)
		}
		ran, _ := os.ReadFile(log)
		for _, want := range []string{"-m /var/garrison garrison " + dir + "/disk/" + dev, "zfs create garrison/ns", "refreservation=10000000000 garrison/reserved"} {
			if !strings.Contains(string(ran), want) {
				t.Errorf("%s: not run: %s\n%s", disk, want, ran)
			}
		}
		if made, err := JoinPool(context.Background(), run, j, "/var/garrison"); made || err != nil {
			t.Errorf("%s, again: %v %v", disk, made, err)
		}
	}
	for disk, why := range map[string]string{"full": "holds data", "ata-none": "no such disk"} {
		reset()
		if _, err := JoinPool(context.Background(), run, Joining{"aldershot", disk}, "/var/garrison"); err == nil || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), "refused") {
			t.Errorf("%s: %v", disk, err)
		}
		if ran, _ := os.ReadFile(log); strings.Contains(string(ran), "create") {
			t.Errorf("%s: made all the same:\n%s", disk, ran)
		}
	}
}
