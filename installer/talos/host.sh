# What install.sh needs of the machine (docs/talos.md): it runs in a privileged
# pod in the machine's namespaces (installer/talos/install.sh), and the machine
# has no shell. Sourced by install.sh.

# Where things are on the machine: Talos keeps only /var. The pool's datasets
# are mounted below POOL_ROOT.
HOST_ETC=/var/lib/garrison/etc
POOL_ROOT=/var/garrison

# zfs, zpool: the machine's own, of Talos's extension, whose version is that of
# its kernel module; commands of this pod too, for install.sh and garrison.
for c in zfs zpool; do
  printf '#!/bin/sh\nexec nsenter -t 1 -m -- %s "$@"\n' "$c" > "/usr/local/bin/$c"
  chmod 755 "/usr/local/bin/$c"
done

# make_pool POOL ID: makes the pool POOL on the disk whose name in
# /dev/disk/by-id ends with ID, or without one on the partition of the
# system's disk that is the pool's (config.py), mounted below /var.
make_pool() {
  local pool=$1 id=$2 disk
  if ! zpool list "$pool" >/dev/null 2>&1; then
    # Made before, on a machine whose system was installed anew: its data stay.
    zpool import -f -o cachefile=none "$pool" >/dev/null 2>&1 || {
      # The machine's own /dev: this pod's has no names by id.
      if [ -n "$id" ]; then
        disk=$(ls /proc/1/root/dev/disk/by-id/ | grep -- "$id\$" | head -n1 || true)
        [ -n "$disk" ] || fail "no disk in /dev/disk/by-id ends with $id"
        disk=by-id/$disk
      else
        disk=by-partlabel/r-pool
        [ -e "/proc/1/root/dev/disk/$disk" ] || fail "the system's disk has no partition for the pool (r-pool)"
      fi
      zpool create -f -o ashift=12 -O compression=lz4 -O atime=off -m "$POOL_ROOT" "$pool" "/dev/disk/$disk"
    }
  fi
  zfs list "$pool/ns" >/dev/null 2>&1 || zfs create "$pool/ns"
}

# headroom POOL: an empty dataset POOL/reserved holding a tenth of the pool,
# at least 1G, so nothing fills it to the last byte: ZFS needs room even to
# delete. To get out of a full pool, a root admin lowers it (zfs set
# refreservation=1G POOL/reserved), deletes, and sets it back; the
# installer sets it again only where none is (docs/storage.md, "Space").
headroom() {
  local pool=$1 size
  zfs list "$pool/reserved" >/dev/null 2>&1 && return 0
  size=$(( $(zpool list -Hp -o size "$pool") / 10 ))
  [ "$size" -ge 1073741824 ] || size=1073741824
  zfs create -o canmount=off -o mountpoint=none -o refreservation="$size" "$pool/reserved"
}

# every_headroom: headroom on every pool of the machine that holds apps' data
# (docs/storage.md).
every_headroom() {
  local pool
  for pool in $(zpool list -H -o name 2>/dev/null); do
    if zfs list "$pool/ns" >/dev/null 2>&1; then headroom "$pool"; fi
  done
}

# import_image: gives the machine's containerd the image on stdin.
import_image() { ctr --address /run/containerd/containerd.sock --namespace k8s.io images import -; }

# cluster_dns RULES: RULES into CoreDNS's settings, before what it does with a
# name by itself. Talos writes its Corefile once, when the cluster is made.
cluster_dns() {
  local old new
  old=$(kubectl --namespace kube-system get configmap coredns --output 'jsonpath={.data.Corefile}')
  new=$(RULES=$1 python3 -c '
import os, re, sys
corefile = re.sub(r"(?ms)^    # Garrison\n.*?^    # end of Garrison\n", "", sys.stdin.read())
rules = "".join("    " + l + "\n" for l in os.environ["RULES"].strip("\n").split("\n"))
head, sep, rest = corefile.partition(".:53 {\n")
if not sep: sys.exit("no server block in the Corefile")
sys.stdout.write(head + sep + "    # Garrison\n" + rules + "    # end of Garrison\n" + rest)' <<<"$old")
  [ "$new" != "$old" ] || return 0
  kubectl --namespace kube-system create configmap coredns --from-literal "Corefile=$new" --dry-run=client --output yaml |
    kubectl apply --server-side --force-conflicts --filename - >/dev/null
  kubectl --namespace kube-system rollout restart deployment coredns >/dev/null
  kubectl --namespace kube-system rollout status deployment coredns --timeout 300s >/dev/null
}
