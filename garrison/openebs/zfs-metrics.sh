#!/bin/sh
# zfs-metrics.sh: every minute, this machine's ZFS pools and datasets as
# Prometheus metrics, into $OUT/zfs.prom, which node-exporter serves (its
# textfile collector). Runs in the zfs DaemonSet's pod, in the host's mount
# namespace for zfs and zpool. Each metric names the machine ($NODE_NAME),
# as Prometheus knows node-exporter only by its pod's address.
#
#   garrison_zfs_pool_{size,allocated,free}_bytes{machine,pool}
#   garrison_zfs_pool_fragmentation_percent{machine,pool}
#   garrison_zfs_pool_healthy{machine,pool,health}       1 if ONLINE
#   garrison_zfs_dataset_{used,available,snapshots,quota}_bytes{machine,dataset,unit,kind}
#       kind: app (an environment's data), share, moved (an old copy left
#       by a move), copy (another machine's data, <pool>/copies/<machine>/ns/...),
#       other; unit: from garrison/ns/<unit>/... or the copy's ns/<unit>; quota 0: none
#   garrison_zfs_pool_disk_info{machine,pool,disk,id,model,kind,link}   1 per disk of
#       a pool: disk its device (nvme0n1) or a file's path, id its stable
#       name in /dev/disk/by-id (which holds make and model), kind nvme,
#       ssd, hdd or file, link an NVMe's PCIe link as it runs ("PCIe 5 x4")
#   garrison_zfs_pool_class{machine,pool,class}         1: the kind of its slowest disk
#   garrison_zfs_metrics_updated_seconds{machine}
set -u
OUT=${OUT:-/metrics}
host() { nsenter -t 1 -m -- "$@"; }

# family NAME HELP: a gauge's header, then its lines from stdin.
family() {
  echo "# HELP $1 $2"
  echo "# TYPE $1 gauge"
  sed "s/^/$1/"
}

# pools AWK-EXPRESSION: "{labels} value" per pool, from zpool list.
pools() {
  printf '%s\n' "$POOLS" | awk -F'\t' -v m="$NODE_NAME" '
    NF >= 6 { l = "{machine=\"" m "\",pool=\"" $1 "\""; v = '"$1"'; if (v != "-") print l "} " v }'
}

# datasets FIELD: "{labels} value" per dataset, the value from FIELD of
# zfs list (2 used, 3 available, 4 snapshots, 5 quota).
datasets() {
  printf '%s\n' "$DATASETS" | awk -F'\t' -v m="$NODE_NAME" -v f="$1" '
    NF >= 5 {
      n = split($1, a, "/")
      unit = (a[2] == "ns" && n >= 3) ? a[3] : ""
      if (a[2] == "copies" && a[4] == "ns" && n >= 5) unit = a[5]
      kind = "other"
      if (a[2] == "copies") kind = "copy"
      else if ($1 ~ /\.moved-/) kind = "moved"
      else if ($1 ~ /\/stacks\//) kind = "app"
      else if ($1 ~ /\/shares\//) kind = "share"
      print "{machine=\"" m "\",dataset=\"" $1 "\",unit=\"" unit "\",kind=\"" kind "\"} " $f
    }'
}

# disks: "pool<TAB>disk<TAB>id<TAB>model<TAB>kind<TAB>link" per disk of each
# pool, read on the host: its devices from zpool's verbose list, each
# partition traced to its disk, the disk's stable name, model and kind from
# /dev/disk/by-id and /sys.
disks() {
  host sh -c '
    zpool list -v -H -P 2>/dev/null | awk -F"\t" "/^[^\t]/ { p = \$1 } /^\t/ && \$2 ~ /^\// { print p \"\t\" \$2 }" |
    while IFS="	" read -r pool dev; do
      real=$(readlink -f "$dev")
      case $real in
        /dev/*) ;;
        *) printf "%s\t%s\t\ta file on the system disk\tfile\t\n" "$pool" "$dev"; continue ;;
      esac
      name=${real#/dev/}
      disk=$name
      [ -e "/sys/class/block/$name/partition" ] && disk=$(basename "$(dirname "$(readlink -f "/sys/class/block/$name")")")
      id=
      for l in /dev/disk/by-id/*; do
        case $l in *-part[0-9]*|*/wwn-*|*/nvme-eui.*|*/nvme-nvme.*|*_[0-9]) continue ;; esac
        [ "$(readlink -f "$l")" = "/dev/$disk" ] && { id=${l##*/}; break; }
      done
      model=$(cat "/sys/block/$disk/device/model" 2>/dev/null | sed "s/  *$//")
      link=
      case $disk in
        nvme*) kind=nvme
          speed=$(cut -d" " -f1 "/sys/block/$disk/device/device/current_link_speed" 2>/dev/null)
          width=$(cat "/sys/block/$disk/device/device/current_link_width" 2>/dev/null)
          case $speed in 2.5) gen=1 ;; 5.0) gen=2 ;; 8.0) gen=3 ;; 16.0) gen=4 ;; 32.0) gen=5 ;; 64.0) gen=6 ;; *) gen= ;; esac
          [ -n "$gen" ] && link="PCIe $gen x$width" ;;
        *) [ "$(cat "/sys/block/$disk/queue/rotational" 2>/dev/null)" = 1 ] && kind=hdd || kind=ssd ;;
      esac
      printf "%s\t%s\t%s\t%s\t%s\t%s\n" "$pool" "$disk" "$id" "$model" "$kind" "$link"
    done'
}

# esc: a label value with its backslashes and quotes escaped.
esc() { sed 's/\\/\\\\/g; s/"/\\"/g'; }

mkdir -p "$OUT"
while :; do
  POOLS=$(host zpool list -Hp -o name,size,alloc,free,frag,health 2>/dev/null)
  DATASETS=$(host zfs list -Hp -t filesystem -o name,used,avail,usedbysnapshots,quota 2>/dev/null)
  DISKS=$(disks)
  if [ -n "$POOLS" ]; then
    {
      pools '$2' | family garrison_zfs_pool_size_bytes "Size of the ZFS pool."
      pools '$3' | family garrison_zfs_pool_allocated_bytes "Space allocated in the ZFS pool."
      pools '$4' | family garrison_zfs_pool_free_bytes "Free space in the ZFS pool."
      pools '$5' | family garrison_zfs_pool_fragmentation_percent "Fragmentation of the pool's free space."
      printf '%s\n' "$POOLS" | awk -F'\t' -v m="$NODE_NAME" 'NF >= 6 { print "{machine=\"" m "\",pool=\"" $1 "\",health=\"" $6 "\"} " ($6 == "ONLINE" ? 1 : 0) }' |
        family garrison_zfs_pool_healthy "1 if the pool is ONLINE; its health in the label."
      printf '%s\n' "$DISKS" | esc | awk -F'\t' -v m="$NODE_NAME" 'NF >= 5 {
          print "{machine=\"" m "\",pool=\"" $1 "\",disk=\"" $2 "\",id=\"" $3 "\",model=\"" $4 "\",kind=\"" $5 "\",link=\"" $6 "\"} 1" }' |
        family garrison_zfs_pool_disk_info "A disk of a ZFS pool: its stable name, model, kind (nvme, ssd, hdd, file) and NVMe link."
      printf '%s\n' "$DISKS" | awk -F'\t' -v m="$NODE_NAME" '
          BEGIN { rank["file"] = 0; rank["hdd"] = 1; rank["ssd"] = 2; rank["nvme"] = 3 }
          NF >= 5 { if (!($1 in c) || rank[$5] < rank[c[$1]]) c[$1] = $5 }
          END { for (p in c) print "{machine=\"" m "\",pool=\"" p "\",class=\"" c[p] "\"} 1" }' |
        family garrison_zfs_pool_class "1: a pool's class, the kind of its slowest disk."
      datasets 2 | family garrison_zfs_dataset_used_bytes "Space a dataset uses, with its children and snapshots."
      datasets 3 | family garrison_zfs_dataset_available_bytes "Space a dataset may still use: its quota's rest, or the pool's."
      datasets 4 | family garrison_zfs_dataset_snapshots_bytes "Space only a dataset's snapshots hold."
      datasets 5 | family garrison_zfs_dataset_quota_bytes "A dataset's quota; 0 for none."
      echo "{machine=\"$NODE_NAME\"} $(date +%s)" | family garrison_zfs_metrics_updated_seconds "When these ZFS metrics were written."
    } > "$OUT/zfs.prom.tmp" && mv "$OUT/zfs.prom.tmp" "$OUT/zfs.prom"
  fi
  sleep 60
done
