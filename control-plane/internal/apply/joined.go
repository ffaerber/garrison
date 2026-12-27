package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// A machine that joins on Talos (docs/nodes.md) comes without a pool: its
// configuration says on which disk it goes, as the node's annotation
// PoolDiskAnnotation, and the deployer makes it through the zfs pod there.

// PoolDiskAnnotation is the disk for the pool of a machine that joined: its
// name in /dev/disk/by-id, or SystemDisk for the rest of the system's disk.
const PoolDiskAnnotation = "garrison.io/pool-disk"

// SystemDisk says that the pool shares the system's disk.
const SystemDisk = "system"

// JoinedAnnotation marks a node whose pool is there.
const JoinedAnnotation = "garrison.io/joined"

// Joining is a machine that joined and has no mark yet.
type Joining struct{ Name, Disk string }

// JoiningMachines are the machines that joined and are ready, with their zfs
// pod, but not marked: their pool is to be made.
func JoiningMachines(ctx context.Context, run Runner) ([]Joining, error) {
	out, err := run(ctx, nil, nil, "kubectl", "get", "nodes", "--selector", "!"+MainNodeLabel, "--output", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Name        string            `json:"name"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("kubectl get nodes: %w", err)
	}
	var js []Joining
	for _, n := range l.Items {
		a := n.Metadata.Annotations
		if a[PoolDiskAnnotation] == "" || a[JoinedAnnotation] != "" {
			continue
		}
		out, err := run(ctx, nil, nil, "kubectl", "get", "pods", "--namespace", "garrison", "--selector", ZFSPods, "--field-selector", "spec.nodeName="+n.Metadata.Name,
			"--output", `jsonpath={.items[0].status.conditions[?(@.type=="Ready")].status}`)
		// It has none yet, or one that still fetches its tools.
		if err != nil || strings.TrimSpace(string(out)) != "True" {
			continue
		}
		js = append(js, Joining{Name: n.Metadata.Name, Disk: a[PoolDiskAnnotation]})
	}
	return js, nil
}

// JoinPool makes the pool DefaultPool of a machine that joined, mounted at
// root, as the installer makes the main one's (installer/talos/host.sh),
// unless it is there: made is false then. A disk that holds anything is
// refused: the setup empties the one a person chose.
func JoinPool(ctx context.Context, run Runner, j Joining, root string) (made bool, err error) {
	ctx = WithNode(ctx, j.Name)
	out, err := run(ctx, nil, nil, "sh", "-c", joinScript, "join-pool", DefaultPool, j.Disk, root)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := lines[len(lines)-1]
	if err != nil {
		if last == "" {
			last = err.Error()
		}
		if strings.Contains(err.Error(), "exit status 3") {
			return false, errors.Join(ErrPoolRefused, errors.New(last))
		}
		return false, errors.New(last)
	}
	return last == "made", nil
}

// MarkJoined marks the machine as one whose pool is there.
func MarkJoined(ctx context.Context, run Runner, name string) error {
	_, err := run(ctx, nil, nil, "kubectl", "annotate", "node", name, "--overwrite", JoinedAnnotation+"=yes")
	return err
}

// joinScript: sh -c joinScript join-pool POOL DISK ROOT, in the zfs pod of the
// machine. It ends with `made` or `there`, or exits 3, saying why. Begun
// before and cut off, it goes on. DISKS, for tests, stands for /dev/disk.
const joinScript = `set -eu
pool=$1 disk=$2 root=$3 disks=${DISKS:-/dev/disk}
refuse() { echo "$*"; exit 3; }
said=there
if ! zpool list -H -o name "$pool" >/dev/null 2>&1; then
  if [ "$disk" = system ]; then
    dev=$disks/by-partlabel/r-pool
    [ -e "$dev" ] || refuse "the system's disk has no partition for the pool (r-pool)"
  else
    dev=
    for d in "$disks"/by-id/*"$disk"; do [ ! -e "$d" ] || { dev=$d; break; }; done
    [ -n "$dev" ] || refuse "$disk: no such disk on this machine"
    real=$(readlink -f "$dev")
    if [ -n "$(lsblk -nro NAME "$real" | sed 1d)" ] || [ -n "$(blkid -p -o value -s TYPE "$real" 2>/dev/null || true)" ]; then
      refuse "$disk holds data: partitions, a filesystem or an old pool. Empty it first"
    fi
  fi
  zpool create -f -o ashift=12 -O compression=lz4 -O atime=off -m "$root" "$pool" "$dev"
  said=made
fi
zfs list "$pool/ns" >/dev/null 2>&1 || zfs create "$pool/ns"
if ! zfs list "$pool/reserved" >/dev/null 2>&1; then
  size=$(( $(zpool list -Hp -o size "$pool") / 10 ))
  [ "$size" -ge 1073741824 ] || size=1073741824
  zfs create -o canmount=off -o mountpoint=none -o refreservation="$size" "$pool/reserved"
fi
echo "$said"
`
