package apply

import (
	"context"
	"errors"
	"slices"
	"strings"

	"garrison/control-plane/internal/stack"
)

// ErrPoolRefused is a pool MakePool will not make as it stands: a disk
// missing, in use, holding data not listed under erase, or of another
// kind than the pool's class. It is tried again once pools.yaml changes.
var ErrPoolRefused = errors.New("refused")

// MakePool makes the pool p on its machine, unless one of its name is
// there: made is false then. The script runs on the machine: in the host's
// namespaces, or on Talos in the zfs pod, which has the commands and the
// machine's /dev (NodeExec, garrison/openebs). It checks every disk first and changes nothing
// unless all pass; then it makes the pool, its dataset ns for apps'
// data, its headroom (<pool>/reserved, a tenth, as the installer's
// headroom) and its Sanoid entry (docs/storage.md, "Pools by kind of disk").
func MakePool(ctx context.Context, run Runner, p stack.PoolSpec) (made bool, err error) {
	ctx = WithNode(ctx, p.Machine)
	if _, err := run(ctx, nil, nil, "zpool", "list", "-H", "-o", "name", p.Name); err == nil {
		return false, nil
	}
	args := []string{"-c", poolScript, "make-pool", p.Name, p.ClassOf(), p.Layout}
	for _, d := range p.Disks {
		erase := "0"
		if slices.Contains(p.Erase, d) {
			erase = "1"
		}
		args = append(args, erase+":"+d)
	}
	out, err := run(ctx, nil, nil, "sh", args...)
	if err == nil {
		return true, nil
	}
	// The script says why on its last line; refused (exit 3) or failed.
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	why := lines[len(lines)-1]
	if why == "" {
		why = err.Error()
	}
	if strings.Contains(err.Error(), "exit status 3") {
		return false, errors.Join(ErrPoolRefused, errors.New(why))
	}
	return false, errors.New(why)
}

// poolScript makes a pool: sh -c poolScript make-pool NAME CLASS LAYOUT
// ERASE:DISK... (ERASE 1 where the disk may be erased). It exits 3, saying
// why on its last line, when a disk does not pass.
//
// What is mounted, and the files, are the machine's own, by its first process:
// lsblk in a pod sees only the pod's mounts, and a disk in use would look free.
//
// BYID, SYSBLOCK, HOSTROOT and MOUNTS, for tests, stand for /dev/disk/by-id,
// /sys/block, the machine's / and its mounts.
const poolScript = `set -eu
pool=$1 class=$2 layout=$3; shift 3
byid=${BYID:-/dev/disk/by-id} sys=${SYSBLOCK:-/sys/block}
host=${HOSTROOT-/proc/1/root} mounts=${MOUNTS:-/proc/1/mountinfo}
[ -r "$mounts" ] || { echo "cannot read what is mounted on this machine"; exit 1; }
refuse() { echo "$*"; exit 3; }
# mounted BASE: the disk BASE or a partition of it is mounted on the machine.
mounted() {
  for f in "$sys/$1/dev" "$sys/$1"/*/dev; do
    [ -r "$f" ] || continue
    if awk -v d="$(cat "$f")" '$3 == d { found = 1 } END { exit !found }' "$mounts"; then return 0; fi
  done
  return 1
}
rank() { case $1 in nvme) echo 3;; ssd) echo 2;; hdd) echo 1;; *) echo 9;; esac; }
devs= slowest=
for a in "$@"; do
  erase=${a%%:*} d=${a#*:}
  case $d in
    /*) [ -f "$host$d" ] || refuse "$d: no such file on this machine"
        devs="$devs $d"; continue ;;
  esac
  dev=$byid/$d
  [ -e "$dev" ] || refuse "$d: no such disk on this machine (ls /dev/disk/by-id shows its disks)"
  real=$(readlink -f "$dev"); base=${real##*/}
  [ -e "$sys/$base" ] || refuse "$d: is a partition ($base), not a whole disk"
  case $base in
    nvme*) kind=nvme ;;
    *) if [ "$(cat "$sys/$base/queue/rotational")" = 1 ]; then kind=hdd; else kind=ssd; fi ;;
  esac
  if [ -z "$slowest" ] || [ "$(rank "$kind")" -lt "$(rank "$slowest")" ]; then slowest=$kind; fi
  if mounted "$base" || lsblk -nro MOUNTPOINT "$real" | grep -q .; then refuse "$d ($base) is in use: mounted, or swap"; fi
  if [ -n "$(lsblk -nro NAME "$real" | sed 1d)" ] || [ -n "$(blkid -p -o value -s TYPE "$real" 2>/dev/null || true)" ]; then
    [ "$erase" = 1 ] || refuse "$d ($base) holds data: partitions, a filesystem or an old pool. To erase it, list it under erase: too"
  fi
  devs="$devs $real"
done
if [ -n "$slowest" ] && [ "$slowest" != "$class" ]; then
  refuse "the pool's class is $class, but its slowest disk is $slowest: name it after $slowest, or give it class: $slowest"
fi
for a in "$@"; do
  erase=${a%%:*} d=${a#*:}
  case $d in /*) continue ;; esac
  [ "$erase" = 1 ] && wipefs -a "$(readlink -f "$byid/$d")" >/dev/null
done
# shellcheck disable=SC2086
zpool create -f -o ashift=12 -O compression=lz4 -O atime=off -m none "$pool" $layout $devs
zfs create -o mountpoint=none "$pool/ns"
size=$(( $(zpool list -Hp -o size "$pool") / 10 ))
[ "$size" -ge 1073741824 ] || size=1073741824
zfs create -o canmount=off -o mountpoint=none -o refreservation="$size" "$pool/reserved"
if [ -f /etc/sanoid/sanoid.conf ] && ! grep -qF "[$pool/ns]" /etc/sanoid/sanoid.conf; then
  printf '\n[%s]\n  use_template = garrison\n  recursive = yes\n' "$pool/ns" >> /etc/sanoid/sanoid.conf
fi
echo "made $pool"
`
