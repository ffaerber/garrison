# What install.sh needs of the machine, on Talos (docs/talos.md), where it runs
# in a privileged pod in the machine's namespaces (installer/talos/install.sh)
# and the machine has no shell. Sourced after installer/node.sh, some of whose
# functions it replaces.

# Where things are on the machine: Talos keeps only /var. The pool's datasets
# are mounted below POOL_ROOT.
HOST_ETC=/var/lib/garrison/etc
POOL_ROOT=/var/garrison
MAIN_NODE=
# The zfs pod brings what else the deployer runs on data, and takes the
# scheduled snapshots (garrison/openebs).
TOOLS_IMAGE=alpine:3.25
TOOLS_PACKAGES=rsync,smartmontools,lsblk,blkid,wipefs
SNAPSHOTS=pod

# zfs, zpool: the machine's own, of Talos's extension, whose version is that of
# its kernel module; commands of this pod too, for install.sh and garrison.
for c in zfs zpool; do
  printf '#!/bin/sh\nexec nsenter -t 1 -m -- %s "$@"\n' "$c" > "/usr/local/bin/$c"
  chmod 755 "/usr/local/bin/$c"
done

machine_name() { :; }    # Talos has it from its configuration

# talos_pool POOL ID: makes the pool POOL on the disk whose name in
# /dev/disk/by-id ends with ID, or without one on the partition of the
# system's disk that is the pool's (config.py), mounted below /var.
talos_pool() {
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
