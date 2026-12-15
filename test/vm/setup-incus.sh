#!/usr/bin/env bash
# test/vm/setup-incus.sh [POOL_SIZE]: sets up Incus on this computer for the
# test VMs (test/vm/vm.sh), once; run again, it leaves what exists. It
# installs Incus and the ZFS tools, and makes
#   - the storage pool `default`: ZFS in a file of POOL_SIZE (300GiB), with
#     no repartitioning on a computer whose disk is ext4. A VM copied from
#     another is based on the image they both came from (zfs.clone_copy
#     rebase), not a clone of the other: as a clone, it kept the VM it was
#     copied from, deleted, below Incus's `deleted`; vm_restore copies the
#     trunk's VM from its snapshot at every run, and the deleted VMs piled
#     up, a generation each, until the pool was full;
#   - the bridge `incusbr0`, 10.98.0.1/24, with NAT;
#   - the profile `default`, a VM's disk on that pool and a NIC on it;
#   - ZFS's cache (ARC) at most 4 GiB: by default it may take most of the
#     memory, which Linux does not count as free, and each VM caches its
#     own disk anyway.
# Needs sudo. Afterwards, `sudo usermod -aG incus-admin $USER` and a new
# login let Incus run without sudo; until then vm.sh uses `sudo -n incus`.
set -euo pipefail
size=${1:-300GiB}

if ! command -v incus >/dev/null || ! command -v zpool >/dev/null; then
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q incus zfsutils-linux
fi
sudo modprobe zfs
arc=$((4 << 30))
[ "$(cat /etc/modprobe.d/zfs-arc.conf 2>/dev/null)" = "options zfs zfs_arc_max=$arc" ] ||
  echo "options zfs zfs_arc_max=$arc" | sudo tee /etc/modprobe.d/zfs-arc.conf >/dev/null
echo "$arc" | sudo tee /sys/module/zfs/parameters/zfs_arc_max >/dev/null

if ! sudo incus storage show default >/dev/null 2>&1; then
  sudo incus storage create default zfs size="$size"
fi
[ "$(sudo incus storage get default zfs.clone_copy)" = rebase ] ||
  sudo incus storage set default zfs.clone_copy=rebase
if ! sudo incus network show incusbr0 >/dev/null 2>&1; then
  sudo incus network create incusbr0 ipv4.address=10.98.0.1/24 ipv4.nat=true ipv6.address=none
fi
sudo incus profile device show default | grep -q '^root:' ||
  sudo incus profile device add default root disk path=/ pool=default
sudo incus profile device show default | grep -q '^eth0:' ||
  sudo incus profile device add default eth0 nic name=eth0 network=incusbr0
sudo incus storage list
echo "Incus is ready for test/vm/steps.sh"
