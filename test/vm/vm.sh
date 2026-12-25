#!/usr/bin/env bash
# test/vm/vm.sh: the test VMs, Incus VMs (QEMU on KVM). steps.sh, dns.sh and
# ask-bank.sh source it; the Python tools and people run it as a command:
#
#   test/vm/vm.sh exec VM -- COMMAND...   COMMAND in VM, as ubuntu in its home
#   test/vm/vm.sh list                    each VM and its state: NAME,STATE
#   test/vm/vm.sh ip VM                   its address
#
# Incus is set up once with test/vm/setup-incus.sh: a storage pool that
# copies by reference (ZFS), so a VM made from a snapshot takes no time and
# no space until it writes, and its fixture stays as it is. It is run as
# `incus` when the user may (the group incus-admin), else `sudo -n incus`.

VM_ROOT=${ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
# The image and the size of every VM.
VM_IMAGE=images:ubuntu/26.04/cloud
VM_CPUS=4 VM_MEMORY=8 VM_DISK=40   # GB

# ic ARGS...: incus, as this user when it may, else through sudo.
ic() {
  if [ -z "${VM_INCUS:-}" ]; then
    if command incus list --format csv >/dev/null 2>&1; then
      VM_INCUS=incus
    elif sudo -n incus list --format csv >/dev/null 2>&1; then
      VM_INCUS="sudo -n incus"
    else
      echo "Incus does not answer: set it up with test/vm/setup-incus.sh (test/README.md)" >&2
      return 1
    fi
  fi
  $VM_INCUS "$@"
}
# A clone keeps its fixture's /etc/machine-id, and so the DHCP client ID
# made of it: two clones got the same address. Each VM asks for its address
# by its MAC instead, which Incus makes anew for every copy; cloud-init
# writes this again in a copy, as a copy is a new instance to it.
VM_NETWORK='version: 2
ethernets:
  default:
    match: {name: "en*"}
    dhcp4: true
    dhcp-identifier: mac'
# vm_agent NAME: waits up to 3 minutes until Incus's agent in the VM answers.
vm_agent() {
  local i
  for i in $(seq 90); do
    ic exec "$1" -- true >/dev/null 2>&1 && return 0
    sleep 2
  done
  echo "the VM $1 does not answer (Incus's agent)" >&2
  return 1
}

# vm_list: each VM, NAME,STATE, the state one of running, stopped or
# another word in lower case (starting, frozen, ...).
vm_list() { ic list --format csv --columns ns 2>/dev/null | awk -F, '{ print $1 "," tolower($2) }'; }
# vm_exists NAME: whether the VM exists.
vm_exists() { vm_list | cut -d, -f1 | grep -qx "$1"; }
# vm_state NAME: its state, as vm_list says it; nothing when there is none.
vm_state() { vm_list | awk -F, -v n="$1" '$1 == n { print $2 }'; }

# vm_launch NAME: a new Ubuntu 26.04 VM, booted and set up by cloud-init.
vm_launch() {
  ic launch "$VM_IMAGE" "$1" --vm --config limits.cpu=$VM_CPUS \
    --config limits.memory=${VM_MEMORY}GiB --device root,size=${VM_DISK}GiB \
    --config cloud-init.network-config="$VM_NETWORK" || return 1
  # cloud-init's status 2 is done with warnings.
  vm_agent "$1" && { ic exec "$1" -- cloud-init status --wait >/dev/null || [ $? = 2 ]; }
}

# vm_launch_iso NAME ISO [DISK_GB]: a new VM with an empty disk, booting
# ISO, an install image (installer/iso): the disk comes first, so the
# firmware goes on to the ISO while the disk is empty, and boots the disk
# once something is installed on it.
vm_launch_iso() {
  ic init "$1" --empty --vm --config limits.cpu=$VM_CPUS --config limits.memory=${VM_MEMORY}GiB \
    --device root,size=${3:-$VM_DISK}GiB --device root,boot.priority=10 >/dev/null || return 1
  ic config device add "$1" install disk source="$(realpath "$2")" boot.priority=5 >/dev/null || return 1
  ic start "$1"
}

# vm_exec NAME COMMAND...: COMMAND in the VM as ubuntu, in its home, with
# this stdin.
vm_exec() {
  local name=$1; shift
  [ "${1:-}" != -- ] || shift
  ic exec "$name" --cwd /home/ubuntu -- sudo -u ubuntu -H -- "$@"
}

# vm_push FILE NAME PATH: FILE to PATH in the VM, relative to ubuntu's home,
# owned by ubuntu.
vm_push() {
  local to=$3; [[ $to == /* ]] || to=/home/ubuntu/$to
  ic file push --quiet "$1" "$2$to" && ic exec "$2" -- chown ubuntu: "$to"
}
# vm_pull NAME PATH FILE: PATH in the VM (relative to ubuntu's home) to FILE.
vm_pull() {
  local from=$2; [[ $from == /* ]] || from=/home/ubuntu/$from
  ic file pull --quiet "$1$from" "$3"
}

# vm_start NAME: boots it and waits for its agent; nothing for a VM that runs.
vm_start() {
  [ "$(vm_state "$1")" = running ] || ic start "$1" || return 1
  vm_agent "$1"
}
# vm_stop NAME [--force]: shuts it down (within five minutes), or turns it
# off; nothing for a VM that is stopped.
vm_stop() {
  [ "$(vm_state "$1")" != stopped ] || return 0
  if [ "${2:-}" = --force ]; then ic stop "$1" --force; else ic stop "$1" --timeout 300; fi
}
# vm_delete NAME: the VM and its snapshots are gone. A VM busy with an
# operation (a start, as the scenario reboot leaves one) refuses to be
# deleted: tried again for up to five minutes, as a VM left running holds
# up every scenario after it.
vm_delete() {
  local i
  for i in $(seq 60); do
    ic delete "$1" --force 2>/dev/null && return 0
    ic info "$1" >/dev/null 2>&1 || return 0
    sleep 5
  done
  ic delete "$1" --force
}
# vm_memory NAME SIZE: its memory, e.g. 3G, from its next boot.
vm_memory() { ic config set "$1" limits.memory="${2%G}GiB"; }
# vm_memory_left NAME: how many GB more of this computer's memory the
# running VM may still take, up to its limit. QEMU takes memory as the guest
# first touches it, its cache too, and does not give it back: a VM just
# booted holds little of what it will.
vm_memory_left() {
  ic query "/1.0/instances/$1/state" 2>/dev/null |
    python3 -c 'import json, sys; m = json.load(sys.stdin)["memory"]; print(max(0, m["total"] - m["usage"]) >> 30)' 2>/dev/null ||
    echo 0
}
# vm_ip NAME: the VM's address on the network of this computer.
vm_ip() {
  ic list "^$1\$" --format csv --columns 4 | grep -oE '[0-9.]+ \(en[a-z0-9]+\)' | head -n1 | cut -d' ' -f1
}

# vm_snapshot NAME SNAP STAMP: a snapshot SNAP of the stopped VM, recording
# STAMP, as the config the VM has when it is taken.
vm_snapshot() { ic config set "$1" user.stamp="$3" && ic snapshot create "$1" "$2"; }
# vm_stamp NAME SNAP: the STAMP that snapshot recorded; nothing without one.
vm_stamp() { ic config get "$1/$2" user.stamp 2>/dev/null || true; }
# vm_unsnapshot NAME SNAP: that snapshot is gone.
vm_unsnapshot() { ic snapshot delete "$1" "$2"; }
# vm_restore NAME SNAP: the stopped VM as it was at the snapshot, in place:
# its later snapshots are dropped (zfs.remove_snapshots), and so are NAME's
# own copies made from them (NAME-*: the fixtures below the trunk, stale
# once it goes back), first: ZFS cannot drop a snapshot a copy came from,
# and Incus forgets the snapshots even when the restore fails. It fails
# then, and the VM is to be made anew from nothing: making it again as a
# copy of SNAP kept the VM it replaced, deleted, below Incus's `deleted`, for
# as long as the copy lived, a generation at every run, until 19 of them had
# filled the pool and the running VM stood still.
vm_restore() {
  ic storage volume set default "virtual-machine/$1" zfs.remove_snapshots true </dev/null 2>/dev/null || true
  local v from kept
  kept=" $(ic snapshot list "$1" -f csv -c n </dev/null | sed "/^$2\$/q" | tr '\n' ' ') "
  for v in $(ic list -f csv -c n </dev/null | grep "^$1-"); do
    from=$(vm_copied_from "$v" "$1") || continue
    [[ $kept == *" $from "* ]] || vm_delete "$v" >&2
  done
  # Snapshots Incus made for a copy (copy-*) stay when the copy is gone, and
  # it refuses to go back past them: those nothing was copied from go. ZFS
  # itself refuses to destroy one that something was.
  local snap
  for snap in $(sudo -n zfs list -H -t snapshot -o name -r "default/virtual-machines/$1" "default/virtual-machines/$1.block" 2>/dev/null | grep '@copy-'); do
    if sudo -n zfs destroy "$snap" </dev/null; then echo "a copy's leftover snapshot is gone: $snap" >&2
    else echo "a copy's snapshot is still in use: $snap, by $(sudo -n zfs get -H -o value clones "$snap")" >&2; fi
  done
  ic snapshot restore "$1" "$2" </dev/null
}
# vm_copied_from VM NAME: the snapshot of NAME that VM was copied from, as
# ZFS knows it (its disk's origin), also by way of copies deleted since: a
# failed scenario's VM is kept while the fixture it came from is made anew.
# Fails if it is no copy of NAME's.
vm_copied_from() {
  local origin=default/virtual-machines/$1.block
  while :; do
    origin=$(sudo -n zfs get -H -o value origin "${origin%@*}" 2>/dev/null) || return 1
    case $origin in
      "default/virtual-machines/$2.block@"*) break ;;
      default/deleted/virtual-machines/*@*) ;;
      *) return 1 ;;
    esac
  done
  origin=${origin##*@}
  echo "${origin#snapshot-}"
}
# vm_freezable NAME: the stopped VM may be snapshotted with its memory
# (vm_freeze): room for it beside its disk, and only devices QEMU can save.
vm_freezable() {
  ic config set "$1" migration.stateful=true </dev/null &&
    ic config device set "$1" root size.state="$((VM_MEMORY + 2))GiB" </dev/null
}
# vm_freeze NAME SNAP: a snapshot SNAP of the running VM, its memory in it.
# Paused first: Incus copies the memory of a VM that runs over and over until
# it holds still, which a machine with Kubernetes on it never does. What the
# guest caches is dropped, as it would be written too. When it booted is
# written down for test/e2e/ready.sh, as its clock will be set on (vm_clock).
vm_freeze() {
  local rc=0
  vm_exec "$1" -- sudo sh -c 'echo $(($(date +%s) - $(cut -d. -f1 /proc/uptime))) > /run/garrison-booted
    sync; echo 3 > /proc/sys/vm/drop_caches' </dev/null
  ic pause "$1" </dev/null || return 1
  ic snapshot create "$1" "$2" --stateful </dev/null || rc=1
  ic resume "$1" </dev/null >/dev/null 2>&1 || true
  vm_clock "$1"
  return $rc
}
# vm_jump NAME SNAP: the VM, running or stopped, as it was at the snapshot
# SNAP of vm_freeze: running, its programs in the middle of what they did. It
# takes half a minute, most of it reading the memory.
vm_jump() { ic snapshot restore "$1" "$2" --stateful </dev/null && vm_agent "$1" && vm_clock "$1"; }
# vm_clock NAME: the VM's clock is this computer's: one that was paused, or
# jumped back, goes on from the time it had.
vm_clock() { vm_exec "$1" -- sudo date -s "@$(date +%s)" </dev/null >/dev/null; }
# vm_rename NAME NEW: the stopped VM is called NEW.
vm_rename() { ic rename "$1" "$2" </dev/null; }
# vm_pool_free: the space free in the VMs' storage pool, in GB.
vm_pool_free() { echo $(($(sudo -n zfs get -Hp -o value available default) >> 30)); }
# vm_clone NAME SNAP DEST: DEST, stopped, a new VM as NAME was at its
# snapshot SNAP; NAME stays as it is.
vm_clone() { ic copy "$1/$2" "$3"; }

# Run as a command.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  case ${1:-} in
    # Incus's client in place of this shell: what runs it under timeout
    # stops the command itself.
    exec)
      name=${2:?usage: test/vm/vm.sh exec VM -- COMMAND...}; shift 2
      [ "${1:-}" != -- ] || shift
      ic version >/dev/null   # chooses VM_INCUS
      exec $VM_INCUS exec "$name" --cwd /home/ubuntu -- sudo -u ubuntu -H -- "$@" ;;
    list|ip|state) cmd=$1; shift; "vm_$cmd" "$@" ;;
    *) echo "usage: test/vm/vm.sh exec VM -- COMMAND... | list | ip VM | state VM" >&2; exit 2 ;;
  esac
fi
