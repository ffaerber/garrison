#!/bin/sh
# snapshots.sh pod|host: with pod, takes and prunes the scheduled snapshots
# with Sanoid, every 15 minutes, on a machine without a package of it (Talos).
# With host, the machine's own timer does (installer/node.sh, whose settings
# these are), and this only waits. Runs in the zfs DaemonSet's pod.
[ "$1" = pod ] || exec sleep infinity
until apk add --no-cache sanoid >/dev/null; do sleep 10; done
# The machine's own zfs, whose version is its kernel module's.
for c in zfs zpool; do
  printf '#!/bin/sh\nexec nsenter -t 1 -m -- %s "$@"\n' "$c" > "/usr/local/bin/$c"
  chmod 755 "/usr/local/bin/$c"
done
export PATH=/usr/local/bin:$PATH
mkdir -p /etc/sanoid
# units: the dataset for apps' data of each pool.
units() { zfs list -H -o name -t filesystem -d 1 2>/dev/null | grep -E '^[^/]+/ns$'; }
[ -e /etc/sanoid/sanoid.defaults.conf ] || cp "$(find / -xdev -name sanoid.defaults.conf 2>/dev/null | head -n 1)" /etc/sanoid/
while :; do
  now=$(units)
  {
    for ds in garrison/system $now; do
      printf '[%s]\n  use_template = garrison\n  recursive = yes\n\n' "$ds"
    done
    cat <<'SANOID'
[template_garrison]
  frequently = 0
  hourly = 24
  daily = 30
  monthly = 6
  yearly = 0
  autosnap = yes
  autoprune = yes
SANOID
  } > /etc/sanoid/sanoid.conf
  sanoid --take-snapshots --force-update --verbose
  sanoid --prune-snapshots
  # A pool made meanwhile (apply.MakePool) has its snapshots within a minute.
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    sleep 60
    [ "$(units)" = "$now" ] || break
  done
done
