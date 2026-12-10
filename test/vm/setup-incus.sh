#!/usr/bin/env bash
# test/vm/setup-incus.sh [POOL_SIZE]: sets up Incus on this computer for the
# test VMs (test/vm/vm.sh), once; run again, it leaves what exists. It
# installs Incus and the ZFS tools, and makes
#   - the storage pool `default`: ZFS in a file of POOL_SIZE (300GiB), so a
#     VM copied from a snapshot is a ZFS clone, made at once, with no
#     repartitioning on a computer whose disk is ext4;
#   - the bridge `incusbr0`, 10.98.0.1/24, with NAT;
#   - the profile `default`, a VM's disk on that pool and a NIC on it.
# Needs sudo. Afterwards, `sudo usermod -aG incus-admin $USER` and a new
# login let Incus run without sudo; until then vm.sh uses `sudo -n incus`.
set -euo pipefail
size=${1:-300GiB}

if ! command -v incus >/dev/null || ! command -v zpool >/dev/null; then
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q incus zfsutils-linux
fi
sudo modprobe zfs

if ! sudo incus storage show default >/dev/null 2>&1; then
  sudo incus storage create default zfs size="$size"
fi
if ! sudo incus network show incusbr0 >/dev/null 2>&1; then
  sudo incus network create incusbr0 ipv4.address=10.98.0.1/24 ipv4.nat=true ipv6.address=none
fi
sudo incus profile device show default | grep -q '^root:' ||
  sudo incus profile device add default root disk path=/ pool=default
sudo incus profile device show default | grep -q '^eth0:' ||
  sudo incus profile device add default eth0 nic name=eth0 network=incusbr0
sudo incus storage list
echo "Incus is ready for test/vm/steps.sh"
