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
#   garrison_zfs_dataset_{used,available,snapshots,live,quota,reserved}_bytes{machine,dataset,unit,kind}
#       live: its own data, without snapshots and children; quota: its
#       refquota (a volume's size, live data alone) if set, else its quota;
#       reserved: room kept for it (reservation or refreservation), as the
#       pool's headroom (<pool>/reserved) and the platform's datasets have
#       kind: app (an environment's data), share, moved (an old copy left
#       by a move), copy (another machine's data, <pool>/copies/<machine>/ns/...),
#       other; unit: from garrison/ns/<unit>/... or the copy's ns/<unit>; quota 0: none
#   garrison_zfs_pool_disk_info{machine,pool,disk,id,model,kind,link}   1 per disk of
#       a pool: disk its device (nvme0n1) or a file's path, id its stable
#       name in /dev/disk/by-id (which holds make and model), kind nvme,
#       ssd, hdd or file, link an NVMe's PCIe link as it runs ("PCIe 5 x4")
#   garrison_zfs_pool_class{machine,pool,class}         1: the kind of its slowest disk
#   garrison_zfs_pool_disk_online{machine,pool,disk,state}  1 if ZFS has the disk
#       ONLINE; its state (DEGRADED, FAULTED, REMOVED, UNAVAIL) in the label.
#       A disk that vanished is named by its /dev/disk/by-id name.
#   garrison_zfs_pool_disk_errors{machine,pool,disk,type}  ZFS's read, write
#       and checksum errors of the disk, since the pool was imported or cleared
#   garrison_disk_kernel_errors{machine,disk}   the kernel's complaints about
#       the disk since boot: I/O errors, and an NVMe controller's timeouts,
#       resets and failures. A drive that drops off the bus (a Samsung 990
#       PRO waking badly from a power-saving state) shows here while its SMART
#       still looks perfect.
#   garrison_disk_smart_healthy{machine,disk}   1 if SMART says PASSED; every
#       10 minutes, with smartctl on the machine, a sleeping HDD not woken
#   garrison_disk_smart_{wear_percent,spare_percent,media_errors,error_log_entries,temperature_celsius}{machine,disk}
#       what SMART says, where the drive tells it: wear is NVMe's
#       Percentage Used or a SATA SSD's Wear_Leveling_Count; media errors
#       NVMe's Media and Data Integrity Errors or a disk's reallocated,
#       pending and uncorrectable sectors
#   garrison_disk_spare_bytes{machine,disk,id,model,kind,holds}   the size of a
#       whole disk that nothing uses: in no pool, not mounted, no swap, not a
#       stick or card that comes and goes. holds says what is on it ("2
#       partitions: ntfs, ext4"), empty for an empty one
#   garrison_zfs_metrics_updated_seconds{machine}
#
# It also keeps the snapshots of each volume (a dataset under <pool>/ns
# with a refquota, its size) to SNAPSHOT_ROOM times its size: past that,
# its oldest snapshot goes, one a minute (prune). A volume's size caps its
# live data alone, so snapshots never stop an app's writes; this keeps them
# from filling the pool (docs/storage.md, "Space").
set -u
OUT=${OUT:-/metrics}
host() { nsenter -t 1 -m -- "$@"; }
# host_sh SCRIPT: runs SCRIPT on the machine, or, where that has no shell
# (Talos), here, with the machine's zfs and zpool; its /dev is mounted here,
# and /sys is its own.
if host sh -c true 2>/dev/null; then
  host_sh() { host sh -c "$1"; }
else
  for c in zfs zpool; do
    printf '#!/bin/sh\nexec nsenter -t 1 -m -- %s "$@"\n' "$c" > "/usr/local/bin/$c"
    chmod 755 "/usr/local/bin/$c"
  done
  export PATH=/usr/local/bin:$PATH
  command -v smartctl >/dev/null || until apk add --no-cache smartmontools blkid >/dev/null; do sleep 10; done
  host_sh() { sh -c "$1"; }
fi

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
# zfs list (2 used, 3 available, 4 snapshots, 7 live), or q its limit
# (refquota, else quota) or r what is reserved for it.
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
      v = $f
      if (f == "q") v = ($6 > 0) ? $6 : $5
      if (f == "r") v = ($8 > $9) ? $8 : $9
      print "{machine=\"" m "\",dataset=\"" $1 "\",unit=\"" unit "\",kind=\"" kind "\"} " v
    }'
}

# disks: "pool<TAB>disk<TAB>id<TAB>model<TAB>kind<TAB>link<TAB>state<TAB>read<TAB>write<TAB>cksum"
# per disk of each pool, read on the host: its devices with their state and
# errors from zpool status, each partition traced to its disk, the disk's
# stable name, model and kind from /dev/disk/by-id and /sys. A device that
# vanished keeps the name ZFS knows it by ("was /dev/..." for one ZFS no
# longer finds).
disks() {
  host_sh '
    zpool status -P -p 2>/dev/null | awk "
      /^ *pool: / { p = \$2; next }
      /^config:/ { c = 1; next }
      /^errors:/ { c = 0; next }
      c && NF >= 5 {
        d = \$1
        if (d !~ /^\//) { d = \"\"; for (i = 6; i < NF; i++) if (\$i == \"was\") d = \$(i + 1) }
        if (d ~ /^\//) print p \"\t\" d \"\t\" \$2 \"\t\" \$3 \"\t\" \$4 \"\t\" \$5
      }" |
    while IFS="	" read -r pool dev state r w c; do
      real=$(readlink -f "$dev")
      case $real in
        /dev/*) ;;
        *) printf "%s\t%s\t\ta file on the system disk\tfile\t\t%s\t%s\t%s\t%s\n" "$pool" "$dev" "$state" "$r" "$w" "$c"; continue ;;
      esac
      name=${real#/dev/}
      disk=$name id= model= link=
      if [ ! -e "/sys/class/block/$name" ]; then
        # Gone from the machine: named as ZFS knew it.
        id=$(basename "$dev" | sed "s/-part[0-9]*$//")
        disk=$id
        case $id in nvme*) kind=nvme ;; *) kind=ssd ;; esac
        printf "%s\t%s\t%s\t\t%s\t\t%s\t%s\t%s\t%s\n" "$pool" "$disk" "$id" "$kind" "$state" "$r" "$w" "$c"
        continue
      fi
      [ -e "/sys/class/block/$name/partition" ] && disk=$(basename "$(dirname "$(readlink -f "/sys/class/block/$name")")")
      for l in /dev/disk/by-id/*; do
        case $l in *-part[0-9]*|*/wwn-*|*/nvme-eui.*|*/nvme-nvme.*|*_[0-9]) continue ;; esac
        [ "$(readlink -f "$l")" = "/dev/$disk" ] && { id=${l##*/}; break; }
      done
      model=$(cat "/sys/block/$disk/device/model" 2>/dev/null | sed "s/  *$//")
      case $disk in
        nvme*) kind=nvme
          speed=$(cut -d" " -f1 "/sys/block/$disk/device/device/current_link_speed" 2>/dev/null)
          width=$(cat "/sys/block/$disk/device/device/current_link_width" 2>/dev/null)
          case $speed in 2.5) gen=1 ;; 5.0) gen=2 ;; 8.0) gen=3 ;; 16.0) gen=4 ;; 32.0) gen=5 ;; 64.0) gen=6 ;; *) gen= ;; esac
          [ -n "$gen" ] && link="PCIe $gen x$width" ;;
        *) [ "$(cat "/sys/block/$disk/queue/rotational" 2>/dev/null)" = 1 ] && kind=hdd || kind=ssd ;;
      esac
      printf "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n" "$pool" "$disk" "$id" "$model" "$kind" "$link" "$state" "$r" "$w" "$c"
    done'
}

# spares: "disk<TAB>id<TAB>model<TAB>kind<TAB>bytes<TAB>holds" per whole disk
# that nothing uses. What is mounted, and swapped to, is asked of the
# machine's first process, as a pod sees only its own mounts. A disk that
# something else holds (LUKS, LVM, RAID) is in use too. A disk is read only when
# it is new or its partitions changed, as reading would wake a sleeping one
# every minute: what it held is kept in SEEN. SYSBLOCK, BYID, DEV and
# PROC, for tests, stand for /sys/block, /dev/disk/by-id, /dev and /proc.
spares() {
  host_sh "pooled='$(printf '%s\n' "$DISKS" | awk -F'\t' 'NF >= 5 { printf " %s ", $2 }')' sys='${SYSBLOCK:-/sys/block}' byid='${BYID:-/dev/disk/by-id}' devs='${DEV:-/dev}' proc='${PROC:-/proc}' seen='${SEEN:-/run/garrison-spares}'"'
    [ -r "$proc/1/mountinfo" ] || exit 0
    mkdir -p "$seen"
    for s in "$sys"/*; do
      disk=${s##*/}
      case $disk in nvme*n[0-9]*|sd*|vd*|hd*|xvd*) ;; *) continue ;; esac
      case $pooled in *" $disk "*) continue ;; esac
      [ "$(cat "$s/removable" 2>/dev/null)" = 1 ] && continue
      [ "$(cat "$s/ro" 2>/dev/null)" = 1 ] && continue
      size=$(cat "$s/size" 2>/dev/null)
      [ "${size:-0}" -gt 0 ] || continue
      used= n=0 types= parts=
      for d in "$s" "$s/$disk"*; do
        [ -r "$d/dev" ] || continue
        name=${d##*/}
        awk -v d="$(cat "$d/dev")" "\$3 == d { f = 1 } END { exit !f }" "$proc/1/mountinfo" && used=1
        grep -q "^/dev/$name " "$proc/swaps" 2>/dev/null && used=1
        for h in "$d"/holders/*; do [ -e "$h" ] && used=1; done
        [ "$name" = "$disk" ] || n=$((n + 1))
        parts="$parts $name:$(cat "$d/dev"):$(cat "$d/size" 2>/dev/null)"
      done
      [ -z "$used" ] || { rm -f "$seen/$disk"; continue; }
      id=
      for l in "$byid"/*; do
        case $l in *-part[0-9]*|*/wwn-*|*/nvme-eui.*|*/nvme-nvme.*|*_[0-9]) continue ;; esac
        [ "$(readlink -f "$l")" = "$(readlink -f "$devs/$disk")" ] && { id=${l##*/}; break; }
      done
      if [ "$(head -n 1 "$seen/$disk" 2>/dev/null)" = "$id$parts" ]; then
        types=$(sed 1d "$seen/$disk")
      else
        for d in $parts; do
          t=$(blkid -p -o value -s TYPE "$devs/${d%%:*}" 2>/dev/null)
          [ -n "$t" ] && types="$types${types:+, }$t"
        done
        printf "%s\n%s\n" "$id$parts" "$types" > "$seen/$disk"
      fi
      holds=$types
      [ "$n" = 1 ] && holds="1 partition${types:+: $types}"
      [ "$n" -gt 1 ] && holds="$n partitions${types:+: $types}"
      model=$(cat "$s/device/model" 2>/dev/null | sed "s/  *$//")
      case $disk in
        nvme*) kind=nvme ;;
        *) [ "$(cat "$s/queue/rotational" 2>/dev/null)" = 1 ] && kind=hdd || kind=ssd ;;
      esac
      printf "%s\t%s\t%s\t%s\t%s\t%s\n" "$disk" "$id" "$model" "$kind" "$((size * 512))" "$holds"
    done'
}

# kernel_errors DISK...: "disk<TAB>count" per disk, of the kernel's log
# since boot: I/O errors on the disk or its partitions, and an NVMe
# controller's timeouts, resets, aborts and failures (nvme0 for nvme0n1);
# then the devices and controllers the log names that are none of DISK.
kernel_errors() {
  host_sh 'dmesg 2>/dev/null' | awk -v disks="$*" '
    BEGIN { n = split(disks, d, " ") }
    {
      line = $0
      if (match(line, /I\/O error, dev [a-z0-9]+/)) { dev = substr(line, RSTART + 15, RLENGTH - 15); io[dev]++ }
      if (match(line, /nvme nvme[0-9]+: /) && line ~ /timeout|reset|[Ff]ail|down|Removing|Disabling|abort/) {
        ctl = substr(line, RSTART + 5, RLENGTH - 7); nv[ctl]++
      }
    }
    END {
      for (i = 1; i <= n; i++) {
        c = 0
        for (dev in io) if (dev == d[i] || dev ~ ("^" d[i] "p?[0-9]+$")) { c += io[dev]; done[dev] = 1 }
        if (d[i] ~ /^nvme[0-9]+n[0-9]+$/) { ctl = d[i]; sub(/n[0-9]+$/, "", ctl); c += nv[ctl]; done[ctl] = 1 }
        print d[i] "\t" c
      }
      # A drive gone from its pool is listed by its stable name: what the
      # kernel said of it stays here, under its device or controller.
      for (dev in io) if (!(dev in done)) print dev "\t" io[dev]
      for (ctl in nv) if (!(ctl in done)) print ctl "\t" nv[ctl]
    }'
}

# smart DISK: "disk<TAB>healthy<TAB>wear<TAB>spare<TAB>media<TAB>log<TAB>temp"
# from smartctl on the host, empty where the drive does not say; nothing
# without smartctl, or for a sleeping HDD (-n standby: not woken for it).
smart() {
  host_sh "command -v smartctl >/dev/null && smartctl -n standby -H -A /dev/$1" 2>/dev/null | awk -v disk="$1" '
    /overall-health|Health Status/ { h = ($0 ~ /PASSED|OK/) ? 1 : 0 }
    /^Percentage Used:/ { w = $3 + 0 }
    /^Available Spare:/ { s = $3 + 0 }
    /^Media and Data Integrity Errors:/ { m = $NF + 0 }
    /^Error Information Log Entries:/ { l = $NF + 0 }
    /^Temperature:/ { t = $2 + 0 }
    $2 == "Reallocated_Sector_Ct" || $2 == "Current_Pending_Sector" || $2 == "Offline_Uncorrectable" { m += $10; seen = 1 }
    $2 == "Wear_Leveling_Count" { w = 100 - $4 }
    $2 == "Temperature_Celsius" && t == "" { t = $10 + 0 }
    END { if (h != "") print disk "\t" h "\t" w "\t" s "\t" m "\t" l "\t" t }'
}

# smart_all: smart for every disk of the pools, every 10 minutes; in
# between, and while a disk sleeps, what it said last.
smart_all() {
  for d in $(printf '%s\n' "$DISKS" | awk -F'\t' '$5 != "file" && NF >= 5 { print $2 }' | sort -u); do
    if [ $((ROUND % 10)) = 0 ] || [ ! -s "$OUT/.smart-$d" ]; then
      r=$(smart "$d")
      [ -n "$r" ] && printf '%s\n' "$r" > "$OUT/.smart-$d"
    fi
    cat "$OUT/.smart-$d" 2>/dev/null
  done
}

# prune: drops the oldest snapshot of each volume whose snapshots hold more
# than SNAPSHOT_ROOM (1: as much as its size) times its refquota.
prune() {
  printf '%s\n' "$DATASETS" | awk -F'\t' -v room="${SNAPSHOT_ROOM:-1}" '
    NF >= 7 && $1 ~ /\/ns\// && $6 > 0 && $4 > $6 * room { print $1 }' |
  while read -r ds; do
    old=$(host zfs list -H -t snapshot -o name -s creation -d 1 "$ds" 2>/dev/null | head -n 1)
    [ -n "$old" ] || continue
    if host zfs destroy "$old"; then
      echo "zfs-metrics: dropped the snapshot $old: the snapshots of $ds held more than its size"
    fi
  done
}

# esc: a label value with its backslashes and quotes escaped.
esc() { sed 's/\\/\\\\/g; s/"/\\"/g'; }

# For a test: only what the script defines.
[ -z "${ZFS_METRICS_LIB:-}" ] || return 0

mkdir -p "$OUT"
host_sh 'rm -rf /run/garrison-spares'
ROUND=0
while :; do
  POOLS=$(host zpool list -Hp -o name,size,alloc,free,frag,health 2>/dev/null)
  DATASETS=$(host zfs list -Hp -t filesystem -o name,used,avail,usedbysnapshots,quota,refquota,usedbydataset,reservation,refreservation 2>/dev/null)
  DISKS=$(disks)
  SPARES=$(spares)
  [ -z "$DATASETS" ] || prune
  DEVS=$(printf '%s\n' "$DISKS" | awk -F'\t' '$5 != "file" && NF >= 5 { print $2 }' | sort -u)
  # shellcheck disable=SC2086
  KERNEL=$(kernel_errors $DEVS)
  SMART=$(smart_all)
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
      printf '%s\n' "$DISKS" | esc | awk -F'\t' -v m="$NODE_NAME" 'NF >= 7 {
          print "{machine=\"" m "\",pool=\"" $1 "\",disk=\"" $2 "\",state=\"" $7 "\"} " ($7 == "ONLINE" ? 1 : 0) }' |
        family garrison_zfs_pool_disk_online "1 if ZFS has the pool's disk ONLINE; its state in the label."
      printf '%s\n' "$DISKS" | esc | awk -F'\t' -v m="$NODE_NAME" 'NF >= 10 {
          l = "{machine=\"" m "\",pool=\"" $1 "\",disk=\"" $2 "\",type="
          print l "\"read\"} " $8; print l "\"write\"} " $9; print l "\"checksum\"} " $10 }' |
        family garrison_zfs_pool_disk_errors "ZFS's read, write and checksum errors of a pool's disk."
      printf '%s\n' "$SPARES" | esc | awk -F'\t' -v m="$NODE_NAME" 'NF >= 5 {
          print "{machine=\"" m "\",disk=\"" $1 "\",id=\"" $2 "\",model=\"" $3 "\",kind=\"" $4 "\",holds=\"" $6 "\"} " $5 }' |
        family garrison_disk_spare_bytes "The size of a whole disk that nothing uses; what it holds in the label."
      printf '%s\n' "$KERNEL" | awk -F'\t' -v m="$NODE_NAME" 'NF == 2 { print "{machine=\"" m "\",disk=\"" $1 "\"} " $2 }' |
        family garrison_disk_kernel_errors "The kernel's I/O errors and NVMe timeouts, resets and failures of a disk since boot."
      smart_metric() {
        printf '%s\n' "$SMART" | awk -F'\t' -v m="$NODE_NAME" -v f="$1" 'NF >= 2 && $f != "" { print "{machine=\"" m "\",disk=\"" $1 "\"} " $f }' |
          family "garrison_disk_smart_$2" "$3"
      }
      smart_metric 2 healthy "1 if the disk's SMART self-assessment says PASSED."
      smart_metric 3 wear_percent "How much of its rated writes the drive has used, as SMART says."
      smart_metric 4 spare_percent "The NVMe drive's spare blocks left."
      smart_metric 5 media_errors "Media errors: NVMe's media and data integrity errors, or a disk's bad sectors."
      smart_metric 6 error_log_entries "Entries in the NVMe drive's error log."
      smart_metric 7 temperature_celsius "The drive's temperature."
      datasets 2 | family garrison_zfs_dataset_used_bytes "Space a dataset uses, with its children and snapshots."
      datasets 3 | family garrison_zfs_dataset_available_bytes "Space a dataset may still use: its quota's rest, or the pool's."
      datasets 4 | family garrison_zfs_dataset_snapshots_bytes "Space only a dataset's snapshots hold."
      datasets 7 | family garrison_zfs_dataset_live_bytes "Space a dataset's own data uses, without its snapshots and children."
      datasets q | family garrison_zfs_dataset_quota_bytes "A dataset's limit: its refquota (live data) if set, else its quota; 0 for none."
      datasets r | family garrison_zfs_dataset_reserved_bytes "Room kept for a dataset: its reservation or refreservation; 0 for none."
      echo "{machine=\"$NODE_NAME\"} $(date +%s)" | family garrison_zfs_metrics_updated_seconds "When these ZFS metrics were written."
    } > "$OUT/zfs.prom.tmp" && mv "$OUT/zfs.prom.tmp" "$OUT/zfs.prom"
  fi
  ROUND=$((ROUND + 1))
  sleep 60
done
