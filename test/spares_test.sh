#!/usr/bin/env bash
# test/spares_test.sh: which disks garrison/openebs/zfs-metrics.sh calls
# unused, on a fake machine: the ones in a pool, mounted, swapped to, held by
# something else, or removable are not; what an unused one holds is said.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
dir=$(mktemp -d); trap 'rm -rf "$dir"' EXIT
mkdir -p "$dir"/{sys,by-id,dev,proc/1,bin}
# disk NAME ID ROTATIONAL REMOVABLE NUMBER PARTITION...: a disk of 1 GiB.
disk() {
  local name=$1 id=$2 rot=$3 rem=$4 num=$5 i=0 p; shift 5
  mkdir -p "$dir/sys/$name"/{queue,device,holders}
  echo "$rot" > "$dir/sys/$name/queue/rotational"; echo "$rem" > "$dir/sys/$name/removable"
  echo 2097152 > "$dir/sys/$name/size"; echo "$num:0" > "$dir/sys/$name/dev"; echo "Model $name  " > "$dir/sys/$name/device/model"
  touch "$dir/dev/$name"; [ -z "$id" ] || ln -s "$dir/dev/$name" "$dir/by-id/$id"
  for p in "$@"; do i=$((i + 1)); mkdir -p "$dir/sys/$name/$p/holders"; echo "$num:$i" > "$dir/sys/$name/$p/dev"; touch "$dir/dev/$p"; done
}
disk nvme0n1 nvme-System 0 0 1 nvme0n1p1 nvme0n1p2   # mounted, by its partition
disk nvme1n1 nvme-New_SSD 0 0 2                      # new and empty
disk sda ata-In_a_pool 1 0 3 sda1
disk sdb ata-Old_HDD 1 0 4 sdb1 sdb2                 # holds an old system
disk sdc usb-Stick 0 1 5                             # a USB stick
disk sdd ata-Swap 0 0 6 sdd1
disk sde ata-Raid 1 0 7 sde1
disk sdf "" 0 0 8                                    # no stable name
mkdir -p "$dir/sys/loop0"
touch "$dir/sys/sde/sde1/holders/md0"
ln -s "$dir/dev/nvme1n1" "$dir/by-id/nvme-eui.0025"
echo '40 22 1:2 / /var rw - xfs /dev/nvme0n1p2 rw' > "$dir/proc/1/mountinfo"
printf 'Filename Type Size\n/dev/sdd1 partition 100\n' > "$dir/proc/swaps"
printf '#!/bin/sh\necho "$*" >> %s/read\ncase "$*" in *sdb1) echo ntfs ;; *sdb2) echo ext4 ;; esac\n' "$dir" > "$dir/bin/blkid"
# The machine itself is this one: nsenter runs its command as it is.
printf '#!/bin/sh\nwhile [ "$1" != -- ]; do shift; done; shift; exec "$@"\n' > "$dir/bin/nsenter"
chmod 755 "$dir"/bin/*
spares() {
  PATH=$dir/bin:$PATH ZFS_METRICS_LIB=1 SYSBLOCK=$dir/sys BYID=$dir/by-id DEV=$dir/dev PROC=$dir/proc SEEN=$dir/seen \
    sh -c '. ./garrison/openebs/zfs-metrics.sh; DISKS=$(printf "tank\tsda\tata-In_a_pool\tm\thdd"); spares'
}
got=$(spares)
want=$(printf 'nvme1n1\tnvme-New_SSD\tModel nvme1n1\tnvme\t1073741824\t\nsdb\tata-Old_HDD\tModel sdb\thdd\t1073741824\t2 partitions: ntfs, ext4\nsdf\t\tModel sdf\tssd\t1073741824\t')
[ "$got" = "$want" ] || { echo "FAIL  the unused disks are"; echo "$got"; echo "not"; echo "$want"; exit 1; }
echo "ok    the unused disks"

# Looked at once more, no disk is read again, so a sleeping one sleeps on.
: > "$dir/read"
[ "$(spares)" = "$want" ] || { echo "FAIL  the second look differs"; exit 1; }
[ ! -s "$dir/read" ] || { echo "FAIL  read again: $(cat "$dir/read")"; exit 1; }
# One that is partitioned meanwhile is.
mkdir -p "$dir/sys/nvme1n1/nvme1n1p1/holders"; echo 2:1 > "$dir/sys/nvme1n1/nvme1n1p1/dev"
case $(spares) in nvme1n1*'1 partition'*sdb*) true ;; *) false ;; esac && grep -q nvme1n1p1 "$dir/read" || { echo "FAIL  a new partition goes unseen"; exit 1; }
echo "ok    each is read once"
