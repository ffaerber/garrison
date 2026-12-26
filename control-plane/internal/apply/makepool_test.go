package apply

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

// poolHost runs MakePool's script in a fake machine: disks in a by-id
// directory and /sys/block of a temporary directory, and lsblk, blkid,
// wipefs, zpool and zfs as stubs that log their calls. busy names disks
// mounted as lsblk says, data those holding a filesystem. A disk in busy by its
// by-id name has a partition mounted that only the machine's own mounts show.
func poolHost(t *testing.T, kinds map[string]string, busy, data []string) (Runner, func() string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	byid, sys, bin, dev := filepath.Join(dir, "by-id"), filepath.Join(dir, "sys"), filepath.Join(dir, "bin"), filepath.Join(dir, "dev")
	for _, d := range []string{byid, sys, bin, dev} {
		os.MkdirAll(d, 0o755)
	}
	mounts := "22 1 0:20 / /proc rw - proc proc rw\n"
	for name, kind := range kinds { // name: by-id name; the device is sd<n> or nvme<n>n1
		base := "sd" + string(rune('a'+len(name)%26))
		if kind == "nvme" {
			base = "nvme" + string(rune('0'+len(name)%10)) + "n1"
		}
		base += strings.ReplaceAll(name, "-", "")[:3]
		os.WriteFile(filepath.Join(dev, base), nil, 0o644)
		os.Symlink(filepath.Join(dev, base), filepath.Join(byid, name))
		os.MkdirAll(filepath.Join(sys, base, "queue"), 0o755)
		rot := "0"
		if kind == "hdd" {
			rot = "1"
		}
		os.WriteFile(filepath.Join(sys, base, "queue", "rotational"), []byte(rot+"\n"), 0o644)
		// The device's numbers, and its one partition's.
		os.MkdirAll(filepath.Join(sys, base, base+"p1"), 0o755)
		os.WriteFile(filepath.Join(sys, base, "dev"), []byte("8:"+strconv.Itoa(len(name))+"0\n"), 0o644)
		os.WriteFile(filepath.Join(sys, base, base+"p1", "dev"), []byte("8:"+strconv.Itoa(len(name))+"1\n"), 0o644)
		if slices.Contains(busy, name) {
			mounts += "40 22 8:" + strconv.Itoa(len(name)) + "1 / /var rw - xfs /dev/" + base + "p1 rw\n"
		}
	}
	os.WriteFile(filepath.Join(dir, "mountinfo"), []byte(mounts), 0o644)
	log := filepath.Join(dir, "log")
	stub := func(name, body string) {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho \""+name+" $*\" >> "+log+"\n"+body), 0o755)
	}
	mounted, holds := "", ""
	for _, b := range busy {
		mounted += "*" + b + "*) echo /srv ;; "
	}
	for _, b := range data {
		holds += "*" + b + "*) echo ext4 ;; "
	}
	stub("lsblk", `case "$*" in *MOUNTPOINT*) case "$*" in `+mounted+` esac ;; *NAME*) echo x ;; esac`)
	stub("blkid", `case "$*" in `+holds+` esac`)
	stub("wipefs", "")
	stub("zfs", "")
	stub("zpool", `[ "$1" = list ] && echo 21474836480; true`)
	run := func(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		if name == "zpool" && len(args) > 0 && args[0] == "list" {
			return nil, errors.New("no such pool")
		}
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "BYID="+byid, "SYSBLOCK="+sys, "HOSTROOT=", "MOUNTS="+filepath.Join(dir, "mountinfo"))
		out, err := cmd.Output()
		return out, err
	}
	return run, func() string { b, _ := os.ReadFile(log); return string(b) }
}

func TestMakePool(t *testing.T) {
	kinds := map[string]string{"ata-WDC_A": "hdd", "ata-WDC_B": "hdd", "ata-Samsung_870": "ssd", "nvme-Samsung_990": "nvme"}
	ctx := context.Background()

	run, log := poolHost(t, kinds, nil, nil)
	made, err := MakePool(ctx, run, stack.PoolSpec{Machine: "main", Name: "hdd", Layout: "mirror", Disks: []string{"ata-WDC_A", "ata-WDC_B"}})
	if err != nil || !made {
		t.Fatalf("a mirror of two hard disks: %v", err)
	}
	if l := log(); !strings.Contains(l, "zpool create -f -o ashift=12 -O compression=lz4 -O atime=off -m none hdd mirror ") ||
		!strings.Contains(l, "zfs create -o mountpoint=none hdd/ns") || !strings.Contains(l, "refreservation=2147483648 hdd/reserved") {
		t.Errorf("calls:\n%s", l)
	}

	for name, c := range map[string]struct {
		p          stack.PoolSpec
		busy, data []string
		why        string
	}{
		"a missing disk":  {p: stack.PoolSpec{Name: "hdd", Disks: []string{"ata-Nope"}}, why: "no such disk"},
		"the wrong class": {p: stack.PoolSpec{Name: "nvme", Disks: []string{"ata-WDC_A"}}, why: "slowest disk is hdd"},
		"mixed, slowest":  {p: stack.PoolSpec{Name: "ssd", Layout: "mirror", Disks: []string{"ata-Samsung_870", "ata-WDC_A"}}, why: "slowest disk is hdd"},
		"a mounted disk":  {p: stack.PoolSpec{Name: "hdd", Disks: []string{"ata-WDC_A"}}, busy: []string{"sd"}, why: "is in use"},
		// Its own disk, erasing asked for: a pod's lsblk shows no mount of it.
		"the machine's own": {p: stack.PoolSpec{Name: "nvme", Disks: []string{"nvme-Samsung_990"}, Erase: []string{"nvme-Samsung_990"}},
			busy: []string{"nvme-Samsung_990"}, data: []string{"nvme"}, why: "is in use"},
		"data, not erase": {p: stack.PoolSpec{Name: "hdd", Disks: []string{"ata-WDC_A"}}, data: []string{"sd"}, why: "holds data"},
	} {
		run, log := poolHost(t, kinds, c.busy, c.data)
		c.p.Machine = "main"
		_, err := MakePool(ctx, run, c.p)
		if !errors.Is(err, ErrPoolRefused) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", name, err, c.why)
		}
		if l := log(); strings.Contains(l, "zpool create") || strings.Contains(l, "wipefs") {
			t.Errorf("%s: changed something:\n%s", name, l)
		}
	}

	run, log = poolHost(t, kinds, nil, []string{"sd"})
	if _, err := MakePool(ctx, run, stack.PoolSpec{Machine: "main", Name: "hdd", Disks: []string{"ata-WDC_A"}, Erase: []string{"ata-WDC_A"}}); err != nil {
		t.Errorf("data, erased by name: %v", err)
	}
	if l := log(); !strings.Contains(l, "wipefs -a") {
		t.Errorf("not erased:\n%s", l)
	}
}
