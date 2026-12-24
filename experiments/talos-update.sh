#!/usr/bin/env bash
# experiments/talos-update.sh [--remove]: how Talos updates itself where it is
# the machine's own system, in an Incus VM exp-talos-up that plays the
# machine. talos.sh installs OLD; an app with data on ZFS then answers on a
# port, asked every second. Four things in turn, the data compared after each:
#   1. the update to NEW: how long the app is away;
#   2. a version that cannot start: does the machine go back by itself;
#   3. a version that starts but lacks ZFS, so Garrison could not run on it:
#      does Talos keep it, and does its rollback command bring the old back;
#   4. a power loss, to compare how long that takes.
# docs/appliance.md, "Updating the machine's system".
. "$(dirname "$0")/lib.sh"
VM=exp-talos-up
[ "${1:-}" = --remove ] && { remove $VM; exit 0; }
OLD=${OLD:-v1.14.9} NEW=${NEW:-v1.15.0}
export EXP_VM=$VM TALOS_VERSION=$OLD CHECKS=0
"$EXP/talos.sh" || exit 1
work=$BIN/$VM
export TALOSCONFIG=$work/talosconfig KUBECONFIG=$BIN/$VM.kubeconfig
ip=$(vm_ip $VM)
tc() { talosctl --nodes "$ip" --endpoints "$ip" "$@"; }
k() { kubectl --request-timeout=10s "$@"; }

# schematic EXTENSIONS [KERNEL-ARG]: the Image Factory's ID for an image.
schematic() {
  { echo 'customization:'
    [ -z "${2:-}" ] || printf '  extraKernelArgs:\n    - %s\n' "$2"
    echo '  systemExtensions:'; echo '    officialExtensions:'
    printf '      - siderolabs/%s\n' $1
  } | curl -fsS -X POST --data-binary @- https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
}
all="zfs gvisor util-linux-tools"
good=$(schematic "$all") && dead=$(schematic "$all" rdinit=/not-there) && nozfs=$(schematic "gvisor util-linux-tools") || exit 1
image() { echo "factory.talos.dev/metal-installer/$1:$NEW"; }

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
page() { curl -fsS --max-time 2 "http://$ip:30080/"; }
check "it answers" until_true 600 page
sum=$(page)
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

echo "# 2. a version that cannot start"
t=$(date +%s) boot=$(booted)
tc upgrade --image "$(image "$dead")" --timeout 5m 2>&1 | tail -3 | sed 's/^/      /'
back() { local b; b=$(booted) && [ -n "$b" ] && [ "$b" != "$boot" ]; }
if until_true 900 back; then
  echo "ok    the machine went back by itself"
else
  # It hangs: a person, or a watchdog, resets it.
  echo "FAIL  the machine went back by itself (not within 15 minutes)"; failed=$((failed + 1))
  ic console $VM --show-log 2>/dev/null </dev/null | tail -15 | cut -c1-160 | sed 's/^/      /'
  t2=$(date +%s)
  ic restart --force $VM
  check "it does after a reset" until_true 600 back
  echo "      $(($(date +%s) - t2)) s after the reset"
fi
tc read /proc/cmdline 2>/dev/null | grep -o 'rdinit=[^ ]*' | sed 's/^/      still booted with /'
check "the app answers again" until_true 600 runs
check "its data are the same" same
state "after the dead version" "$t"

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
