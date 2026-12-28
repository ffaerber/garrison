#!/usr/bin/env bash
# test/vm/vm.sh: the test VMs, Incus VMs (QEMU on KVM) that run Talos Linux,
# as a machine of Garrison's does (docs/talos.md). steps.sh, dns.sh and
# ask-bank.sh source it; the Python tools and people run it as a command:
#
#   test/vm/vm.sh exec VM -- COMMAND...   COMMAND in VM, in /home/ubuntu
#   test/vm/vm.sh list                    each VM and its state: NAME,STATE
#   test/vm/vm.sh ip VM                   its address
#
# Talos has no shell. Commands run in a pod of the machine's, `box`
# (test/vm/box.yaml), which is in its namespaces and has zfs, kubectl and what
# else the scenarios use. What it keeps is in /var/lib/garrison-tests.
#
# Every VM is a copy of one machine: they share its keys (bin/vm) and its
# address, VM_IP, which Talos's certificates and etcd know it by. So one runs
# at a time; the one that starts takes the address (vm_claim).
#
# Incus is set up once with test/vm/setup-incus.sh: a storage pool that
# copies by reference (ZFS), so a VM made from a snapshot takes no time and
# no space until it writes, and its fixture stays as it is. It is run as
# `incus` when the user may (the group incus-admin), else `sudo -n incus`.

VM_ROOT=${ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
# The size of every VM. The pool is on its one disk, on what Talos leaves.
VM_CPUS=4 VM_MEMORY=8 VM_DISK=95   # GB; Talos takes 60
VM_IP=${VM_IP:-10.98.0.10} VM_MAC=${VM_MAC:-10:66:6a:aa:00:10}
VM_KEYS=$VM_ROOT/bin/vm   # the machine's keys, as the image's page gave them, and Talos's tools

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
# vk ARGS...: kubectl on the VM that runs.
vk() { KUBECONFIG=$VM_KEYS/kubeconfig "$VM_KEYS/bin/kubectl" "$@"; }
# vt ARGS...: talosctl on it.
vt() { TALOSCONFIG=$VM_KEYS/talosconfig "$VM_KEYS/bin/talosctl" --nodes "$VM_IP" --endpoints "$VM_IP" "$@"; }
# vm_box: the box's pod, once it runs.
vm_box() {
  vk --request-timeout=5s --namespace garrison-tests get pods --selector app=box --output json 2>/dev/null | python3 -c '
import json, sys
for p in json.load(sys.stdin)["items"]:
    s = p["status"]
    if not p["metadata"].get("deletionTimestamp") and s["phase"] == "Running" and all(c["ready"] for c in s.get("containerStatuses") or [{"ready": False}]):
        print(p["metadata"]["name"]); break
else: sys.exit(1)' 2>/dev/null
}
# vm_agent NAME: waits up to 5 minutes until the VM's box takes commands. Not
# for a VM that is off: a scenario whose VM never started waited an hour for
# each command that was to collect its logs.
vm_agent() {
  local box end=$((SECONDS + 300))
  while [ $SECONDS -lt $end ]; do
    [ "$(vm_state "$1")" != stopped ] || { echo "the VM $1 is off" >&2; return 1; }
    box=$(vm_box) && vk --request-timeout=10s --namespace garrison-tests exec "$box" -- test -e /ready >/dev/null 2>&1 && return 0
    sleep 2
  done
  echo "the VM $1 takes no commands (its pod garrison-tests/box)" >&2
  return 1
}

# vm_claim NAME: NAME has the address, and no other VM: Incus refuses two
# with one, even if they are stopped.
vm_claim() {
  local v
  for v in $(ic list --format json </dev/null | python3 -c '
import json, sys
for i in json.load(sys.stdin):
    if (i.get("devices") or {}).get("eth0", {}).get("ipv4.address") == sys.argv[1] and i["name"] != sys.argv[2]: print(i["name"])' "$VM_IP" "$1"); do
    if [ "$(vm_state "$v")" != stopped ]; then
      echo "$v runs, and has the address $1 needs: only one test VM runs at a time" >&2; return 1
    fi
    vm_unclaim "$v" || return 1
  done
  [ -n "$1" ] || return 0
  ic config device show "$1" </dev/null | grep -q '^eth0:' ||
    ic config device override "$1" eth0 hwaddr="$VM_MAC" ipv4.address="$VM_IP" </dev/null >/dev/null
}

# vm_unclaim NAME: the stopped VM no longer has the address. One that is being
# deleted, as the last lane is while the next one starts, refuses to be
# changed: tried again for a minute, and fine once it is gone.
vm_unclaim() {
  local i
  for i in $(seq 30); do
    ic config device remove "$1" eth0 </dev/null >/dev/null 2>&1 && return 0
    vm_exists "$1" || return 0
    sleep 2
  done
  ic config device remove "$1" eth0 </dev/null >/dev/null
}

# vm_list: each VM, NAME,STATE, the state one of running, stopped or
# another word in lower case (starting, frozen, ...).
vm_list() { ic list --format csv --columns ns 2>/dev/null | awk -F, '{ print $1 "," tolower($2) }'; }
# vm_exists NAME: whether the VM exists.
vm_exists() { vm_list | cut -d, -f1 | grep -qx "$1"; }
# vm_state NAME: its state, as vm_list says it; nothing when there is none.
vm_state() { vm_list | awk -F, -v n="$1" '$1 == n { print $2 }'; }

# vm_launch NAME: a new VM that Garrison's install image set up, as a person
# does it: the image is built from this checkout, an empty VM starts from it,
# and a browser installs Garrison on its page (test/ui/install.py). New keys,
# as it is a new machine: from the page's download. Then the box.
vm_launch() {
  local iso=$VM_ROOT/bin/garrison-test.iso shots=$VM_ROOT/bin/ui-shots/install
  rm -rf "$VM_KEYS" "$shots"; mkdir -p "$VM_KEYS/bin" "$shots"
  docker build -q -t garrison-ui:test "$VM_ROOT/test/ui" >/dev/null || return 1
  # The code is one the test knows, as no one reads the VM's screen.
  "$VM_ROOT/installer/image/build.sh" --code TEST-CODE --defaults "$VM_ROOT/${ANSWERS:-test/answers/selfsigned.env}" --out "$iso" || return 1
  docker run --rm -u "$(id -u):$(id -g)" -v "$VM_KEYS/bin:/out" --entrypoint cp garrison-setup-tools /usr/local/bin/talosctl /usr/local/bin/kubectl /out/ || return 1
  ic init "$1" --empty --vm --config limits.cpu=$VM_CPUS --config limits.memory=${VM_MEMORY}GiB --config security.secureboot=false \
    --device root,size=${VM_DISK}GiB </dev/null >/dev/null || return 1
  # The disk first: empty, it is passed over for the image; then it boots.
  ic config device set "$1" root boot.priority=20 </dev/null || return 1
  ic storage volume delete default "$1-iso" </dev/null >/dev/null 2>&1 || true
  ic storage volume import default "$iso" "$1-iso" --type=iso </dev/null >/dev/null &&
    ic config device add "$1" iso disk pool=default source="$1-iso" boot.priority=10 </dev/null >/dev/null || return 1
  vm_claim "$1" && ic start "$1" </dev/null || return 1
  vm_install "$1" || return 1
  # The stick is taken out: the VM's copies need none.
  ic config device remove "$1" iso </dev/null >/dev/null && ic storage volume delete default "$1-iso" </dev/null >/dev/null || return 1
  vm_images && vk apply -f "$VM_ROOT/test/vm/box.yaml" >/dev/null && vm_agent "$1"
}
# vm_install NAME: a browser on the page of the VM that starts from the image;
# its keys go to VM_KEYS, the installer's output to bin/install-output.log.
vm_install() {
  local out rc=0
  out=$(mktemp -d "$VM_ROOT/bin/install.XXXXXX") || return 1
  docker run --rm --network host -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$VM_ROOT/test/ui:/ui:ro" -v "$out:/out" -v "$VM_ROOT/bin/ui-shots/install:/shots" \
    -e "ADDRESS=$VM_IP" -e "NAME=$1" -e "DOMAIN=$(vm_answer DOMAIN)" -e "EMAIL=$(vm_answer ADMIN_EMAIL)" -e CODE=TEST-CODE \
    --entrypoint python3 garrison-ui:test /ui/install.py || rc=1
  [ ! -s "$out/output.log" ] || cp "$out/output.log" "$VM_ROOT/bin/install-output.log"
  [ $rc != 0 ] || { (umask 077; python3 -I -m zipfile -e "$out/keys.zip" "$out/keys") && cp -r "$out/keys/garrison-$1/." "$VM_KEYS/"; } || rc=1
  rm -rf "$out"
  return $rc
}
# vm_join VM NAME: a second VM, of its own address (VM_IP2), that starts from the
# image and joins, as NAME, the one that runs: on the page, in a browser, with
# the keys the first one's page gave (test/ui/join.py).
VM_IP2=${VM_IP2:-10.98.0.11}
vm_join() {
  local iso=$VM_ROOT/bin/garrison-test.iso out rc=0 i
  # The image is there since base ran here, else it is built.
  [ -s "$iso" ] || "$VM_ROOT/installer/image/build.sh" --code TEST-CODE --defaults "$VM_ROOT/${ANSWERS:-test/answers/selfsigned.env}" --out "$iso" || return 1
  docker build -q -t garrison-ui:test "$VM_ROOT/test/ui" >/dev/null || return 1
  # Apps only: less memory than the main machine needs.
  ic init "$1" --empty --vm --config limits.cpu=$VM_CPUS --config limits.memory=4GiB --config security.secureboot=false \
    --device root,size=$((VM_DISK + 40))GiB </dev/null >/dev/null &&
    ic config device override "$1" eth0 ipv4.address="$VM_IP2" </dev/null >/dev/null &&
    ic config device set "$1" root boot.priority=20 </dev/null || return 1
  ic storage volume delete default "$1-iso" </dev/null >/dev/null 2>&1 || true
  ic storage volume import default "$iso" "$1-iso" --type=iso </dev/null >/dev/null &&
    ic config device add "$1" iso disk pool=default source="$1-iso" boot.priority=10 </dev/null >/dev/null && ic start "$1" </dev/null || return 1
  out=$(mktemp -d "$VM_ROOT/bin/join.XXXXXX") && mkdir -p "$VM_ROOT/bin/ui-shots/join" || return 1
  (umask 077; cd "$VM_KEYS" && python3 -I -m zipfile -c "$out/keys.zip" talosconfig machine.yaml) &&
    docker run --rm --network host -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$VM_ROOT/test/ui:/ui:ro" -v "$out:/out" -v "$VM_ROOT/bin/ui-shots/join:/shots" \
      -e "ADDRESS=$VM_IP2" -e "NAME=$2" -e "TAKEN=$(vk get nodes --output 'jsonpath={.items[0].metadata.name}')" -e CODE=TEST-CODE \
      --entrypoint python3 garrison-ui:test /ui/join.py || rc=1
  rm -rf "$out"
  [ $rc = 0 ] || return 1
  for i in $(seq 1 240); do
    ! vk wait --for=condition=Ready "node/$2" --timeout=5s >/dev/null 2>&1 || return 0
    sleep 3
  done
  echo "$2 has not joined within 15 minutes" >&2
  vk get nodes --output wide >&2 || true
  return 1
}
# vm_stop_second VM: the second VM is off: Talos is not asked, as vm_stop asks the first.
vm_stop_second() { ic stop "$1" --force </dev/null >/dev/null 2>&1 || true; }
# vm_answer NAME: one of the answers (ANSWERS).
vm_answer() { sed -n "s/^$1=//p" "$VM_ROOT/${ANSWERS:-test/answers/selfsigned.env}"; }
# vm_images: the browser's image, over a gigabyte, into the VM that runs: the
# browser scenarios run it as a pod (test/ui/run.sh). Through a pod, as Talos
# takes no images from outside; pinned, so that the kubelet keeps it.
vm_images() {
  vk apply -f - >/dev/null <<'YAML'
apiVersion: v1
kind: Pod
metadata: { name: images, namespace: kube-system }
spec:
  restartPolicy: Never
  containers:
    - name: images
      image: alpine:3.25
      command: [sh, -ec, "until apk add --no-cache containerd-ctr >/dev/null; do sleep 5; done; touch /ready; exec sleep 3600"]
      readinessProbe: { exec: { command: [test, -e, /ready] }, periodSeconds: 2 }
      securityContext: { privileged: true }
      volumeMounts: [{ name: containerd, mountPath: /run/containerd }]
  volumes: [{ name: containerd, hostPath: { path: /run/containerd } }]
YAML
  vk --namespace kube-system wait --for=condition=Ready pod/images --timeout 300s >/dev/null || return 1
  local i rc=1
  for i in 1 2 3; do
    ! docker save garrison-ui:test | vk --namespace kube-system exec -i images -- ctr --address /run/containerd/containerd.sock --namespace k8s.io images import - >/dev/null || { rc=0; break; }
    sleep 5
  done
  [ $rc = 0 ] && vk --namespace kube-system exec images -- ctr --address /run/containerd/containerd.sock --namespace k8s.io images label docker.io/library/garrison-ui:test io.cri-containerd.pinned=pinned >/dev/null || rc=1
  vk --namespace kube-system delete pod images --grace-period 1 >/dev/null
  return $rc
}

# VM_SHELL: what runs a command in the box. The shell stays in front of it: the
# connection ends once a program closes its own output, as `cat > FILE` does,
# and what was still to come in is lost (Kubernetes 1.38, containerd 2.3.9).
# shellcheck disable=SC2016
# It waits for /ready first, as after a restart Kubernetes shows the box as ready
# from before for a while, though it is only installing its commands.
VM_SHELL='for i in $(seq 300); do [ ! -e /ready ] || break; sleep 1; done; cd /home/ubuntu || exit 1; "$@"; exit $?'
# vm_exec NAME COMMAND...: COMMAND in the VM's box, in /home/ubuntu, as root,
# with this stdin.
vm_exec() {
  local name=$1 box; shift
  [ "${1:-}" != -- ] || shift
  box=$(vm_box) || { vm_agent "$name" && box=$(vm_box); } || return 1
  # shellcheck disable=SC2016
  vk --namespace garrison-tests exec -i "$box" -- sh -c "$VM_SHELL" sh "$@"
}

# vm_push FILE NAME PATH: FILE to PATH in the VM, relative to /home/ubuntu.
# Checked by its size, and tried again: a connection that is cut, as while
# Kubernetes settles, ends the copy short without an error.
vm_push() {
  local i want have
  want=$(stat -c %s "$1") || return 1
  for i in 1 2 3 4 5; do
    vm_exec "$2" -- sh -c 'cat > "$1"' sh "$3" < "$1" || true
    have=$(vm_exec "$2" -- stat -c %s "$3" </dev/null) || have=
    [ "$have" != "$want" ] || return 0
    echo "copying $1 to $2: ${have:-nothing} of $want bytes arrived; again" >&2
    sleep 5
  done
  return 1
}
# vm_pull NAME PATH FILE: PATH in the VM (relative to /home/ubuntu) to FILE.
vm_pull() { vm_exec "$1" -- cat "$2" > "$3" </dev/null; }

# vm_start NAME: boots it and waits for its box; nothing for a VM that runs.
vm_start() {
  [ "$(vm_state "$1")" = running ] || { vm_claim "$1" && ic start "$1" </dev/null; } || return 1
  vm_agent "$1"
}
# vm_stop NAME [--force]: shuts it down (within five minutes), or turns it
# off; nothing for a VM that is stopped.
vm_stop() {
  local i
  [ "$(vm_state "$1")" != stopped ] || return 0
  if [ "${2:-}" = --force ]; then ic stop "$1" --force </dev/null; return; fi
  vt shutdown --wait=false --force >/dev/null 2>&1 || return 1
  for i in $(seq 100); do
    [ "$(vm_state "$1")" != stopped ] || return 0
    sleep 3
  done
  return 1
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
vm_memory() { ic config set "$1" limits.memory="${2%G}GiB" </dev/null; }
# vm_memory_left NAME: how many GB more of this computer's memory the
# running VM may still take, up to its limit. QEMU takes memory as the guest
# first touches it, its cache too, and does not give it back: a VM just
# booted holds little of what it will.
vm_memory_left() {
  ic query "/1.0/instances/$1/state" 2>/dev/null |
    python3 -c 'import json, sys; m = json.load(sys.stdin)["memory"]; print(max(0, m["total"] - m["usage"]) >> 30)' 2>/dev/null ||
    echo 0
}
# vm_ip NAME: the address of the VM that runs.
vm_ip() { [ "$(vm_state "$1")" != running ] || echo "$VM_IP"; }

# vm_snapshot NAME SNAP STAMP: a snapshot SNAP of the stopped VM, recording
# STAMP, as the config the VM has when it is taken.
# Without input: `incus snapshot create` reads a configuration from it, and
# waits forever where it stays open, as in the background.
vm_snapshot() { ic config set "$1" user.stamp="$3" </dev/null && ic snapshot create "$1" "$2" </dev/null; }
# vm_stamp NAME SNAP: the STAMP that snapshot recorded; nothing without one.
vm_stamp() { ic config get "$1/$2" user.stamp 2>/dev/null || true; }
# vm_unsnapshot NAME SNAP: that snapshot is gone.
vm_unsnapshot() { ic snapshot delete "$1" "$2" </dev/null; }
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
  local v from depth kept
  kept=" $(ic snapshot list "$1" -f csv -c n </dev/null | sed "/^$2\$/q" | tr '\n' ' ') "
  # The copies' copies first (team of deploy, deploy of models): a VM deleted
  # while another hangs on it stays below Incus's `deleted`, and the snapshot
  # it came from as deleted-*, past which Incus does not go back.
  while read -r depth v from; do
    [[ $kept == *" $from "* ]] || { echo "deleting $v, made from $1's later snapshot $from" >&2; vm_delete "$v" >&2; }
  done < <(for v in $(ic list -f csv -c n </dev/null | grep "^$1-"); do
    from=$(vm_copied_from "$v" "$1") && echo "${from#* } $v ${from% *}"
  done | sort -rn)
  vm_claim "$1" && ic snapshot restore "$1" "$2" </dev/null
}
# vm_copied_from VM NAME: the snapshot of NAME that VM was copied from, as
# ZFS knows it (its disk's origin), and by how many steps: also by way of
# another VM, or of a copy deleted since (a failed scenario's VM is kept
# while the fixture it came from is made anew). Fails if it is no copy of
# NAME's.
vm_copied_from() {
  local origin=default/virtual-machines/$1.block steps=0
  while :; do
    origin=$(sudo -n zfs get -H -o value origin "${origin%@*}" 2>/dev/null) || return 1
    steps=$((steps + 1))
    case $origin in
      "default/virtual-machines/$2.block@"*) break ;;
      default/virtual-machines/*@*|default/deleted/virtual-machines/*@*) ;;
      *) return 1 ;;
    esac
  done
  origin=${origin##*@}
  echo "${origin#snapshot-} $steps"
}
# vm_freezable NAME: the stopped VM may be snapshotted with its memory
# (vm_freeze): room for it beside its disk, and only devices QEMU can save (the
# install image is gone since vm_eject).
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
    dmesg | grep -c "rendered updated static pod" > /run/garrison-rendered
    pgrep "^kube-(apiserver|controller|scheduler)" > /run/garrison-control-plane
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
vm_jump() { vm_claim "$1" && ic snapshot restore "$1" "$2" --stateful </dev/null && vm_agent "$1" && vm_clock "$1" && vm_control "$1"; }
# vm_control NAME: waits, after a jump, until the control plane is the one
# that stays. Talos looks at the time by itself, and when it is first to set a
# clock more than 15 minutes behind, it makes new certificates, and the API
# server, the controller manager and the scheduler start again half a minute
# later: a scenario lost its connection in the middle. Each look is a command
# of its own, as they end with the API server.
vm_control() {
  local end=$((SECONDS + 300)) out
  sleep 2
  while [ $SECONDS -lt $end ]; do
    out=$(vm_exec "$1" -- sudo sh -c '
      [ "$(dmesg | grep -c "rendered updated static pod")" -gt "$(cat /run/garrison-rendered)" ] || { echo same; exit; }
      now=$(pgrep "^kube-(apiserver|controller|scheduler)")
      [ "$(echo "$now" | wc -l)" = 3 ] || exit
      for p in $now; do ! grep -qx "$p" /run/garrison-control-plane || exit; done
      kubectl get --raw /readyz >/dev/null 2>&1 && echo new' </dev/null 2>/dev/null)
    case $out in
      same) return 0 ;;
      new) echo "Talos set $1's clock itself: waited for the control plane it started again"; return 0 ;;
    esac
    sleep 3
  done
  echo "the control plane of $1 did not start again after its clock was set" >&2
  return 1
}
# vm_clock NAME: the VM's clock is this computer's: one that was paused, or
# jumped back, goes on from the time it had.
vm_clock() { vm_exec "$1" -- sudo date -s "@$(date +%s)" </dev/null >/dev/null; }
# vm_plug NAME SIZE: a second disk of SIZE is plugged into the running VM.
# Garrison finds it by itself. One left by a run before goes first.
vm_plug() {
  vm_unplug "$1"
  ic storage volume create default "$1-spare" --type=block size="$2" </dev/null >/dev/null &&
    ic config device add "$1" spare disk pool=default source="$1-spare" </dev/null >/dev/null
}
# vm_unplug NAME: that disk is gone, with what is on it.
vm_unplug() {
  ic config device remove "$1" spare </dev/null >/dev/null 2>&1 || true
  ic storage volume delete default "$1-spare" </dev/null >/dev/null 2>&1 || true
}
# vm_eject NAME: the stopped VM no longer has the image it was installed from.
vm_eject() {
  ic config device remove "$1" iso </dev/null >/dev/null 2>&1 || true
  ic storage volume delete default "$1-iso" </dev/null >/dev/null 2>&1 || true
  return 0
}
# vm_rename NAME NEW: the stopped VM is called NEW.
vm_rename() { ic rename "$1" "$2" </dev/null; }
# vm_pool_free: the space free in the VMs' storage pool, in GB.
vm_pool_free() { echo $(($(sudo -n zfs get -Hp -o value available default) >> 30)); }
# vm_clone NAME SNAP DEST: DEST, stopped, a new VM as NAME was at its
# snapshot SNAP; NAME stays as it is.
vm_clone() { ic copy "$1/$2" "$3" </dev/null; }

# Run as a command.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  case ${1:-} in
    # kubectl in place of this shell: what runs it under timeout
    # stops the command itself.
    exec)
      name=${2:?usage: test/vm/vm.sh exec VM -- COMMAND...}; shift 2
      [ "${1:-}" != -- ] || shift
      box=$(vm_box) || { echo "$name does not run, or takes no commands" >&2; exit 1; }
      # shellcheck disable=SC2016
      KUBECONFIG=$VM_KEYS/kubeconfig exec "$VM_KEYS/bin/kubectl" --namespace garrison-tests exec -i "$box" -- sh -c "$VM_SHELL" sh "$@" ;;
    list|ip|state) cmd=$1; shift; "vm_$cmd" "$@" ;;
    *) echo "usage: test/vm/vm.sh exec VM -- COMMAND... | list | ip VM | state VM" >&2; exit 2 ;;
  esac
fi
