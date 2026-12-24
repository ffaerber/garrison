#!/usr/bin/env bash
# experiments/talos-update.sh [--remove]: how Talos updates itself where it is
# the machine's own system, in an Incus VM exp-talos-up that plays the
# machine. talos.sh installs OLD; an app with data on ZFS then answers on a
# port, asked every second. Four things in turn, the data compared after each:
#   1. the update to NEW: how long the app is away;
#   2. a version whose kernel finds nothing to start, and one in which Talos
#      starts and gives up: does the machine go back by itself, after a
#      reset, or only by the boot menu;
#   3. a version that starts but lacks ZFS, so Garrison could not run on it:
#      does Talos keep it, and does its rollback command bring the old back;
#   4. a power loss, to compare how long that takes.
# docs/appliance.md, "Updating the machine's system".
. "$(dirname "$0")/lib.sh"
VM=exp-talos-up
[ "${1:-}" = --remove ] && { remove $VM; exit 0; }
OLD=${OLD:-v1.14.9} NEW=${NEW:-v1.15.0}
export EXP_VM=$VM TALOS_VERSION=$OLD CHECKS=0
# GO_ON=1: the machine is as an earlier run left it; from the broken version on.
[ "${GO_ON:-0}" = 1 ] || "$EXP/talos.sh" || exit 1
work=$BIN/$VM
export TALOSCONFIG=$work/talosconfig KUBECONFIG=$BIN/$VM.kubeconfig
ip=$(vm_ip $VM)
tc() { talosctl --nodes "$ip" --endpoints "$ip" "$@"; }
k() { kubectl --request-timeout=10s "$@"; }

# schematic EXTENSIONS [KERNEL-ARG...]: the Image Factory's ID for an image;
# an argument "-name" takes that one away.
schematic() {
  local exts=$1; shift
  { echo 'customization:'
    [ $# = 0 ] || { echo '  extraKernelArgs:'; printf '    - "%s"\n' "$@"; }
    echo '  systemExtensions:'; echo '    officialExtensions:'
    printf '      - siderolabs/%s\n' $exts
  } | curl -fsS -X POST --data-binary @- https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
}
all="zfs gvisor util-linux-tools"
good=$(schematic "$all") && dead=$(schematic "$all" rdinit=/not-there) && nozfs=$(schematic "gvisor util-linux-tools") || exit 1
gives_up=$(schematic "$all" -talos.platform talos.platform=nowhere) || exit 1
image() { echo "factory.talos.dev/metal-installer/$1:${2:-$NEW}"; }

if [ "${GO_ON:-0}" != 1 ]; then
echo "# an app with data on ZFS"
kubectl apply --server-side -f "https://raw.githubusercontent.com/openebs/zfs-localpv/$ZFS_LOCALPV_VERSION/deploy/zfs-operator.yaml" >/dev/null 2>&1
k -n kube-system patch daemonset openebs-zfs-localpv-node --type=json \
  -p '[{"op":"replace","path":"/spec/template/spec/volumes/1/hostPath/path","value":"/var/openebs/keys"}]' >/dev/null
k apply -f - >/dev/null <<'EOF'
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata: { name: exp-zfs }
provisioner: zfs.csi.openebs.io
parameters: { fstype: zfs, poolname: garrison }
volumeBindingMode: WaitForFirstConsumer
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: { name: data }
spec: { storageClassName: exp-zfs, accessModes: [ReadWriteOnce], resources: { requests: { storage: 2Gi } } }
---
apiVersion: apps/v1
kind: Deployment
metadata: { name: app }
spec:
  strategy: { type: Recreate }
  selector: { matchLabels: { app: app } }
  template:
    metadata: { labels: { app: app } }
    spec:
      containers:
        - name: app
          image: busybox:1.38
          # 200 MB of random data once, its sum served as the page; and a
          # line a second, to see what was written last.
          command: [sh, -c, "cd /data; [ -f sum ] || { dd if=/dev/urandom of=blob bs=1M count=200; sync; md5sum blob > sum; }; mkdir -p www; md5sum blob > www/index.html; (while sleep 1; do date +%s >> beats; done) & exec httpd -f -p 8080 -h /data/www"]
          readinessProbe: { httpGet: { path: /, port: 8080 }, periodSeconds: 1 }
          volumeMounts: [{ name: data, mountPath: /data }]
      volumes: [{ name: data, persistentVolumeClaim: { claimName: data } }]
---
apiVersion: v1
kind: Service
metadata: { name: app }
spec: { type: NodePort, selector: { app: app }, ports: [{ port: 8080, nodePort: 30080 }] }
EOF
fi
page() { curl -fsS --max-time 2 "http://$ip:30080/"; }
if [ "${GO_ON:-0}" = 1 ]; then sum=$(cat "$work/sum"); else
  check "it answers" until_true 600 page
  sum=$(page); echo "$sum" > "$work/sum"
fi
[ -n "$sum" ] || exit 1

# watch: asks the page once a second, a line "<unix time> up|down" each, and
# the machine's Talos version when it answers, until killed.
log=$work/watch.log
: > "$log"
( while :; do if page >/dev/null 2>&1; then echo "$(date +%s) up"; else echo "$(date +%s) down"; fi >> "$log"; sleep 1; done ) &
watcher=$!
trap 'kill $watcher 2>/dev/null' EXIT
# away SINCE: the seconds from the first miss after SINCE to the last.
away() { awk -v s="$1" '$1 >= s && $2 == "down" { if (!a) a = $1; b = $1 } END { print a ? b - a + 1 : 0 }' "$log"; }
version() { tc version --short 2>/dev/null | awk '/Tag:/ { v = $2 } END { print v }'; }
booted() { tc read /proc/sys/kernel/random/boot_id 2>/dev/null; }
zfs_up() { tc get extensions 2>/dev/null | grep -qw zfs; }
runs() { page >/dev/null 2>&1 && sleep 15 && page >/dev/null 2>&1; }
same() { [ "$(page)" = "$sum" ]; }
# state WHAT SINCE: how it stands, in a line.
state() { echo "      $1: $(version), app away for $(away "$2") s"; }
is() { [ "$(version)" = "$1" ]; }

if [ "${GO_ON:-0}" != 1 ]; then
echo "# 1. the update, $OLD to $NEW"
check "the machine runs $OLD" is "$OLD"
t=$(date +%s)
tc upgrade --image "$(image "$good")" --timeout 20m 2>&1 | tail -3 | sed 's/^/      /'
check "it runs $NEW" until_true 900 is "$NEW"
check "with ZFS" until_true 60 zfs_up
check "the app answers again by itself" until_true 600 runs
check "its data are the same" same
state "after the update" "$t"
k get nodes -o wide | sed 's/^/      /'
fi

back() { local b; b=$(booted) && [ -n "$b" ] && [ "$b" != "$boot" ]; }
good_again() { back && is "$NEW" && zfs_up; }
console() { ic console $VM --show-log 2>/dev/null | sed 's/\x1b\[[0-9;=?]*[a-zA-Z]/ /g' | tr -s ' ' | tail -c "${1:-900}" | fold -w 150 | sed 's/^/      /'; echo; }
# menu N: resets the machine and chooses the Nth entry of its boot menu
# (systemd-boot's, five seconds long), as a person at its keyboard would.
menu() {
  ic restart --force $VM
  python3 - "$VM" "$1" <<'PY'
import os, pty, select, subprocess, sys, time
vm, n = sys.argv[1], int(sys.argv[2])
m, s = pty.openpty()
p = subprocess.Popen(["sudo", "-n", "incus", "console", vm], stdin=s, stdout=s, stderr=s, close_fds=True)
seen, end, done = b"", time.time() + 60, False
while time.time() < end and not done:
    if select.select([m], [], [], 1)[0]:
        seen += os.read(m, 65536)
        if b"Boot in" in seen or b"Reboot Into" in seen:
            # Up to the first entry: the arrows, as Home does not get through
            # every serial console.
            for _ in range(6):
                os.write(m, b"\x1b[A"); time.sleep(0.3)
            for _ in range(n - 1):
                os.write(m, b"\x1b[B"); time.sleep(0.4)
            os.write(m, b"\r"); done = True; time.sleep(2)
p.kill()
sys.exit(0 if done else 1)
PY
}
# uncordon: an update takes the node out of use before it restarts, and one
# that ends in the boot menu never puts it back: no pod starts.
uncordon() {
  until_true 120 k get nodes
  k get nodes | grep -q SchedulingDisabled || return 0
  echo "      the node still takes no pods, from the update: kubectl uncordon"
  k uncordon "$VM" >/dev/null
}
# broken WHAT SCHEMATIC: updates to an image that does not come up, under a
# version's name of its own ($OLD), and looks for the way back.
broken() {
  local how="" t t2 n
  echo "# 2. $1"
  t=$(date +%s) boot=$(booted)
  tc upgrade --image "$(image "$2" "$OLD")" --timeout 4m 2>&1 | tail -3 | sed 's/^/      /'
  if until_true 420 good_again; then how="by itself"
  else
    console
    t2=$(date +%s); ic restart --force $VM
    if until_true 240 good_again; then how="after a reset"
    else
      # Each version has two entries, the second to begin from nothing: never
      # that one.
      for n in 1 3; do
        t2=$(date +%s)
        menu $n || { echo "      no boot menu seen"; continue; }
        until_true 240 good_again && { how="by the boot menu, entry $n, $(($(date +%s) - t2)) s after the reset"; break; }
      done
    fi
  fi
  check "the machine is back on $NEW: ${how:-no way found}" test -n "$how"
  [ -n "$how" ] || { console 3000; exit 1; }
  uncordon
  check "the app answers again" until_true 600 runs
  check "its data are the same" same
  state "after it" "$t"
  # Is the way back kept, or does the next reset boot the bad one again?
  boot=$(booted); ic restart --force $VM
  if until_true 240 good_again; then echo "      the next reset boots $NEW"
  else
    echo "      the next reset boots the bad version again; from the menu, talosctl rollback makes the good one the default"
    menu 1; until_true 240 good_again; uncordon
    boot=$(booted); tc rollback 2>&1 | tail -2 | sed 's/^/      /'
    check "after talosctl rollback $NEW boots by itself" until_true 300 good_again
  fi
  until_true 600 runs
}
if [ "${GO_ON:-0}" = 1 ]; then
  # As the first broken version left it, still the boot menu's default.
  echo "# 2. from the boot menu, then talosctl rollback"
  boot=
  menu 1
  check "the good version runs" until_true 240 good_again
  uncordon
  check "the app answers again" until_true 600 runs
  check "its data are the same" same
  boot=$(booted); tc rollback 2>&1 | tail -2 | sed 's/^/      /'
  check "talosctl rollback answers with a restart" until_true 300 back
  echo "      it runs $(version) now"
  boot=$(booted); ic restart --force $VM
  check "after it a reset boots $NEW by itself" until_true 240 good_again
  uncordon
else
  broken "a version whose kernel finds nothing to start" "$dead"
fi
broken "a version in which Talos starts and gives up" "$gives_up"

echo "# 3. a version that starts, without ZFS"
t=$(date +%s) boot=$(booted)
tc upgrade --image "$(image "$nozfs")" --timeout 20m 2>&1 | tail -3 | sed 's/^/      /'
check "it starts" until_true 900 back
lost() { tc get extensions >/dev/null 2>&1 && ! zfs_up; }
check "without ZFS" until_true 120 lost
stays_away() { sleep 180; ! page >/dev/null 2>&1; }
check "the app cannot run on it" stays_away
check "and Talos keeps it: nothing goes back by itself" lost
boot=$(booted) t2=$(date +%s)
tc rollback 2>&1 | tail -2 | sed 's/^/      /'
check "one command brings the version before back" until_true 900 back
check "with ZFS" until_true 60 zfs_up
check "the app answers again" until_true 600 runs
check "its data are the same" same
echo "      from the rollback command to the app: $(($(date +%s) - t2 - 15)) s"
state "with the version without ZFS" "$t"

echo "# 4. a power loss, to compare"
t=$(date +%s) boot=$(booted)
ic restart --force $VM
check "the machine is back" until_true 600 back
check "the app answers again" until_true 600 runs
check "its data are the same" same
state "after the power loss" "$t"

echo "$failed failed"
[ "$failed" = 0 ]
