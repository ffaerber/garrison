#!/usr/bin/env bash
# What the experiments share: the tools they fetch into experiments/bin, the
# Incus calls, and how a check is printed. Sourced, not run.
set -uo pipefail
EXP=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
BIN=$EXP/bin
mkdir -p "$BIN"
export PATH=$BIN:$PATH

# The versions tried: the latest releases on 2026-12-11.
TALOS_VERSION=${TALOS_VERSION:-v1.14.8}
KUBEVIRT_VERSION=${KUBEVIRT_VERSION:-v1.10.0}
CDI_VERSION=${CDI_VERSION:-v1.67.0}
ZFS_LOCALPV_VERSION=${ZFS_LOCALPV_VERSION:-v2.11.2}   # as garrison/openebs
K3S_VERSION=${K3S_VERSION:-v1.37.2+k3s1}               # as Garrison then ran on

# Without input: "incus init" reads its configuration from a pipe that stays
# open, and waits for it forever when started in the background.
ic() { sudo -n incus "$@" </dev/null; }
say() { printf '==> [%s] %s\n' "$(date +%T)" "$*" >&2; }
failed=0
# check NAME COMMAND...: runs COMMAND, prints ok or FAIL with NAME.
check() {
  local name=$1; shift
  if "$@"; then echo "ok    $name"; else echo "FAIL  $name"; failed=$((failed + 1)); fi
}
# until_true SECONDS COMMAND...: COMMAND until it succeeds, for up to SECONDS.
until_true() {
  local deadline=$((SECONDS + $1)); shift
  until "$@" >/dev/null 2>&1; do [ $SECONDS -ge $deadline ] && return 1; sleep 5; done
}

# tools: kubectl, virtctl and talosctl for this computer, once.
tools() {
  [ -x "$BIN/kubectl" ] || { say "fetching kubectl"; curl -fsSL -o "$BIN/kubectl" "https://dl.k8s.io/release/$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/amd64/kubectl" && chmod +x "$BIN/kubectl"; }
  [ -x "$BIN/virtctl" ] || { say "fetching virtctl"; curl -fsSL -o "$BIN/virtctl" "https://github.com/kubevirt/kubevirt/releases/download/$KUBEVIRT_VERSION/virtctl-$KUBEVIRT_VERSION-linux-amd64" && chmod +x "$BIN/virtctl"; }
  [ -x "$BIN/talosctl" ] || { say "fetching talosctl"; curl -fsSL -o "$BIN/talosctl" "https://github.com/siderolabs/talos/releases/download/$TALOS_VERSION/talosctl-linux-amd64" && chmod +x "$BIN/talosctl"; }
}

# vm_ip NAME: the address Incus's DHCP gave the VM, found by its MAC, as a
# VM without Incus's agent (Talos) does not report it.
vm_ip() {
  local mac
  mac=$(ic config get "$1" volatile.eth0.hwaddr) || return 1
  ic network list-leases incusbr0 -f csv | awk -F, -v m="$mac" 'tolower($2) == tolower(m) && $3 ~ /^[0-9.]+$/ { print $3; exit }'
}

# data_disk VM SIZE: a second, empty disk for the VM's ZFS pool. Incus names
# it by its serial (incus_data): the order of sda and sdb differs between VMs made alike.
data_disk() {
  ic storage volume show default "$1-data" >/dev/null 2>&1 || ic storage volume create default "$1-data" --type=block size="$2" >/dev/null
  ic config device show "$1" | grep -q '^data:' || ic config device add "$1" data disk pool=default source="$1-data" >/dev/null
}

# remove VM: the VM and its disks.
remove() {
  ic delete --force "$1" 2>/dev/null || true
  ic storage volume delete default "$1-data" 2>/dev/null || true
  ic storage volume delete default "$1-iso" 2>/dev/null || true
}
