#!/usr/bin/env bash
# test/vm/vm.sh: the test VMs, on Multipass or on Incus. steps.sh, dns.sh
# and ask-bank.sh source it; the Python tools run it as a command:
#
#   test/vm/vm.sh exec VM -- COMMAND...   COMMAND in VM, as ubuntu in its home
#   test/vm/vm.sh list                    each VM and its state: NAME,STATE
#
# VM_ENGINE (the environment, else .env) chooses the engine:
#   multipass  the default: `multipass` VMs (QEMU on KVM)
#   incus      Incus VMs (QEMU on KVM as well), on a storage pool that
#              copies by reference (ZFS or btrfs): a VM made from a
#              snapshot takes no time and no space until it writes, its
#              fixture stays as it is, and several are made at once. Incus
#              is run as `incus` when the user may, else `sudo -n incus`.
#
# Each engine keeps its own VMs and snapshots under the same names: a run on
# one does not see the other's.

VM_ROOT=${ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
if [ -z "${VM_ENGINE:-}" ] && [ -f "$VM_ROOT/.env" ]; then
  VM_ENGINE=$(sed -n 's/^VM_ENGINE=//p' "$VM_ROOT/.env" | tr -d '"'"'"'\r' | head -n1)
fi
VM_ENGINE=${VM_ENGINE:-multipass}
case $VM_ENGINE in
  multipass|incus) ;;
  *) echo "VM_ENGINE is multipass or incus, not $VM_ENGINE" >&2; exit 2 ;;
esac
# The image and the size of every VM.
VM_CPUS=4 VM_MEMORY=8 VM_DISK=40   # GB

# ---------- Multipass ----------

# mp ARGS...: multipass. Multipass 1.17 segfaulted twice when VMs were
# changed at once (a fixture's snapshot while other VMs were restored and
# cloned), and its restarts then failed on the dnsmasq it left behind. So
# commands that change a VM run one at a time, under one lock. A command that
# finds the daemon gone waits for it, bringing it back after half a minute
# with test/vm/revive-multipass.sh when sudo needs no password (see
# AGENTS.md, "Multipass"), up to 10 minutes, then tries once more.
mp() {
  local rc try i
  mkdir -p "$VM_ROOT/bin"
  for try in 1 2; do
    case $1 in
      launch|start|stop|restart|snapshot|restore|clone|delete|purge)
        ( flock 8; command multipass "$@" ) 8>"$VM_ROOT/bin/multipass.lock" ;;
      exec) mp_watched "$@" ;;
      *) command multipass "$@" ;;
    esac
    rc=$?
    [ $rc = 0 ] && return 0
    # A command cut off by the daemon's crash is not run again: it may have
    # changed the VM halfway. Its step fails, and its VM is kept.
    [ $rc = 125 ] && return $rc
    command multipass version 2>/dev/null | grep -q '^multipassd' && return $rc
    echo "==> Multipass's daemon is not answering; waiting for it (see AGENTS.md, Multipass)" >&2
    for i in $(seq 1 120); do
      command multipass version 2>/dev/null | grep -q '^multipassd' && break
      if [ "$i" = 6 ] && sudo -n true 2>/dev/null; then
        echo "==> Bringing Multipass's daemon back" >&2
        ( flock 8; "$VM_ROOT/test/vm/revive-multipass.sh" ) 8>"$VM_ROOT/bin/multipass.lock" >&2 || true
      fi
      sleep 5
    done
  done
  return $rc
}
# mp_watched exec VM -- COMMAND...: multipass exec, given up when Multipass's
# daemon restarts meanwhile. The session of a crashed daemon never ends (a
# step hung for six hours): it is killed, and it returns 125.
mp_watched() {
  local daemon pid now
  daemon=$(pidof multipassd || true)
  # Without the run's lock (fd 8): an exec that outlives the run would
  # hold it, and every later run would find the run still going.
  command multipass "$@" <&0 8>&- &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    sleep 15 &
    wait $! 2>/dev/null
    now=$(pidof multipassd || true)
    if [ -n "$daemon" ] && [ "$now" != "$daemon" ] && kill -0 "$pid" 2>/dev/null; then
      echo "==> Multipass's daemon restarted during: multipass $*; giving it up (see AGENTS.md, Multipass)" >&2
      pkill -P "$pid" 2>/dev/null
      kill "$pid" 2>/dev/null
      sleep 5
      kill -9 "$pid" 2>/dev/null   # a client of the crashed daemon may not end otherwise
      wait "$pid" 2>/dev/null
      return 125
    fi
  done
  wait "$pid"
}

# ---------- Incus ----------

# ic ARGS...: incus, as this user when it may (the group incus-admin), else
# through sudo.
ic() {
  if [ -z "${VM_INCUS:-}" ]; then
    if command incus list --format csv >/dev/null 2>&1; then VM_INCUS=incus; else VM_INCUS="sudo -n incus"; fi
  fi
  $VM_INCUS "$@"
}
# A clone keeps its fixture's /etc/machine-id, and so the DHCP client ID
# made of it: two clones got the same address. Each VM asks for its address
# by its MAC instead, which Incus makes anew for every copy; cloud-init
# writes this again in a copy, as a copy is a new instance to it.
IC_NETWORK='version: 2
ethernets:
  default:
    match: {name: "en*"}
    dhcp4: true
    dhcp-identifier: mac'
# ic_agent NAME: waits up to 3 minutes until Incus's agent in the VM answers.
ic_agent() {
  local i
  for i in $(seq 90); do
    ic exec "$1" -- true >/dev/null 2>&1 && return 0
    sleep 2
  done
  echo "the VM $1 does not answer (Incus's agent)" >&2
  return 1
}

# ---------- the VMs, on either ----------

# vm_daemon: the engine's daemon's process ID, which changes when it crashes.
vm_daemon() {
  case $VM_ENGINE in
    multipass) pidof multipassd || true ;;
    incus) pidof incusd || true ;;
  esac
}

# vm_list: each VM, NAME,STATE, the state one of running, stopped or
# another word in lower case (starting, suspended, ...).
vm_list() {
  case $VM_ENGINE in
    multipass) mp list --format csv 2>/dev/null | awk -F, 'NR > 1 { print $1 "," tolower($2) }' ;;
    incus) ic list --format csv --columns ns 2>/dev/null | awk -F, '{ print $1 "," tolower($2) }' ;;
  esac
}
# vm_exists NAME: whether the VM exists. By name in the list: Multipass's
# info fails for a VM that is running but unreachable.
vm_exists() { vm_list | cut -d, -f1 | grep -qx "$1"; }
# vm_state NAME: its state, as vm_list says it; nothing when there is none.
vm_state() { vm_list | awk -F, -v n="$1" '$1 == n { print $2 }'; }

# vm_launch NAME: a new Ubuntu 26.04 VM, booted and set up by cloud-init.
vm_launch() {
  case $VM_ENGINE in
    multipass) mp launch 26.04 --name "$1" --cpus $VM_CPUS --memory ${VM_MEMORY}G --disk ${VM_DISK}G ;;
    incus)
      ic launch images:ubuntu/26.04/cloud "$1" --vm --config limits.cpu=$VM_CPUS \
        --config limits.memory=${VM_MEMORY}GiB --device root,size=${VM_DISK}GiB \
        --config cloud-init.network-config="$IC_NETWORK" || return 1
      # cloud-init's status 2 is done with warnings.
      ic_agent "$1" && { ic exec "$1" -- cloud-init status --wait >/dev/null || [ $? = 2 ]; } ;;
  esac
}

# vm_exec NAME COMMAND...: COMMAND in the VM as ubuntu, in its home, with
# this stdin, as `multipass exec` runs it.
vm_exec() {
  local name=$1; shift
  [ "${1:-}" != -- ] || shift
  case $VM_ENGINE in
    multipass) mp exec "$name" -- "$@" ;;
    incus) ic exec "$name" --cwd /home/ubuntu -- sudo -u ubuntu -H -- "$@" ;;
  esac
}

# vm_push FILE NAME PATH: FILE to PATH in the VM, relative to ubuntu's home,
# owned by ubuntu.
vm_push() {
  case $VM_ENGINE in
    multipass) mp transfer "$1" "$2:$3" ;;
    incus)
      local to=$3; [[ $to == /* ]] || to=/home/ubuntu/$to
      ic file push --quiet "$1" "$2$to" && ic exec "$2" -- chown ubuntu: "$to" ;;
  esac
}
# vm_pull NAME PATH FILE: PATH in the VM (relative to ubuntu's home) to FILE.
vm_pull() {
  case $VM_ENGINE in
    multipass) mp transfer "$1:$2" "$3" ;;
    incus)
      local from=$2; [[ $from == /* ]] || from=/home/ubuntu/$from
      ic file pull --quiet "$1$from" "$3" ;;
  esac
}

# vm_start NAME: boots it; nothing for a VM that runs.
vm_start() {
  case $VM_ENGINE in
    multipass) mp start "$1" ;;
    incus)
      [ "$(vm_state "$1")" = running ] || ic start "$1" || return 1
      ic_agent "$1" ;;
  esac
}
# vm_stop NAME [--force]: shuts it down (within five minutes), or turns it
# off; nothing for a VM that is stopped.
vm_stop() {
  case $VM_ENGINE in
    multipass) mp stop "$@" ;;
    incus)
      [ "$(vm_state "$1")" != stopped ] || return 0
      if [ "${2:-}" = --force ]; then ic stop "$1" --force; else ic stop "$1" --timeout 300; fi ;;
  esac
}
# vm_delete NAME: the VM and its snapshots are gone.
vm_delete() {
  case $VM_ENGINE in
    multipass) mp delete --purge "$1" ;;
    incus) ic delete "$1" --force ;;
  esac
}
# vm_memory NAME SIZE: its memory, e.g. 3G, from its next boot.
vm_memory() {
  case $VM_ENGINE in
    multipass) mp set "local.$1.memory=$2" ;;
    incus) ic config set "$1" limits.memory="${2%G}GiB" ;;
  esac
}
# vm_ip NAME: the VM's address on the network of this computer.
vm_ip() {
  case $VM_ENGINE in
    multipass) mp info "$1" | awk '/^IPv4:/ { print $2; exit }' ;;
    incus) ic list "^$1\$" --format csv --columns 4 | grep -oE '[0-9.]+ \(en[a-z0-9]+\)' | head -n1 | cut -d' ' -f1 ;;
  esac
}

# vm_snapshot NAME SNAP STAMP: a snapshot SNAP of the stopped VM, recording
# STAMP (an Incus snapshot keeps it as the config the VM had).
vm_snapshot() {
  case $VM_ENGINE in
    multipass) mp snapshot "$1" --name "$2" --comment "$3" ;;
    incus) ic config set "$1" user.stamp="$3" && ic snapshot create "$1" "$2" ;;
  esac
}
# vm_stamp NAME SNAP: the STAMP that snapshot recorded; nothing without one.
vm_stamp() {
  case $VM_ENGINE in
    multipass)
      mp list --snapshots --format csv 2>/dev/null |
        awk -F, -v vm="$1" -v s="$2" '{ gsub(/"/, "") } $1 == vm && $2 == s { print $4 }' ;;
    incus) ic config get "$1/$2" user.stamp 2>/dev/null || true ;;
  esac
}
# vm_unsnapshot NAME SNAP: that snapshot is gone.
vm_unsnapshot() {
  case $VM_ENGINE in
    multipass) mp delete --purge "$1.$2" ;;
    incus) ic snapshot delete "$1" "$2" ;;
  esac
}
# vm_restore NAME SNAP: the stopped VM as it was at the snapshot.
vm_restore() {
  case $VM_ENGINE in
    multipass) mp restore --destructive "$1.$2" ;;
    incus) ic snapshot restore "$1" "$2" ;;
  esac
}
# vm_clone NAME SNAP DEST: DEST, stopped, a new VM as NAME was at its
# snapshot SNAP. Multipass clones only a whole VM: NAME is stopped and
# restored to SNAP for it, one clone at a time (bin/lock-NAME). Incus copies
# the snapshot and leaves NAME as it is.
vm_clone() {
  case $VM_ENGINE in
    multipass)
      (
        flock 9
        # A stop can fail without the VM stopping (Multipass's five minutes,
        # or its daemon brought back meanwhile); restore and clone then
        # refuse. It is about to be restored to its snapshot, so forcing it
        # off is safe.
        if ! mp stop "$1" >/dev/null 2>&1 || [ "$(vm_state "$1")" != stopped ]; then
          mp stop --force "$1" >/dev/null 2>&1 || true
        fi
        mp restore --destructive "$1.$2" >/dev/null &&
          mp clone "$1" --name "$3" >/dev/null
      ) 9>"$VM_ROOT/bin/lock-$1" ;;
    incus) ic copy "$1/$2" "$3" ;;
  esac
}

# Run as a command: test/vm/vm.sh exec|list|ip ...
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  case ${1:-} in
    # The engine's own client in place of this shell, without watchers: what
    # runs it under timeout stops the command itself.
    exec)
      name=${2:?usage: test/vm/vm.sh exec VM -- COMMAND...}; shift 2
      [ "${1:-}" != -- ] || shift
      case $VM_ENGINE in
        multipass) exec multipass exec "$name" -- "$@" ;;
        incus) ic version >/dev/null 2>&1 || true   # chooses VM_INCUS
               exec $VM_INCUS exec "$name" --cwd /home/ubuntu -- sudo -u ubuntu -H -- "$@" ;;
      esac ;;
    list|ip|state) cmd=$1; shift; "vm_$cmd" "$@" ;;
    *) echo "usage: test/vm/vm.sh exec VM -- COMMAND... | list | ip VM | state VM" >&2; exit 2 ;;
  esac
fi
