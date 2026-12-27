#!/usr/bin/env bash
# test/vm/talos.sh [--fresh | --remove]: Garrison on Talos in an Incus VM of
# its own, garrison-talos: an empty VM boots Talos's ISO, installer/talos/
# install.sh installs Garrison on it, and this checks that the platform
# stands: its services, its rules, its data after a restart. No LLM.
# --fresh begins with a new VM; without it, an installed one is installed
# over, as an admin may. The VM stays, for a look; --remove removes it.
#
# The scenarios of steps.sh do not run on it yet (docs/talos.md, The tests).
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
VM=garrison-talos
WORK=$PWD/bin/talos
DOMAIN=home.test
ic() { sudo -n incus "$@" </dev/null; }
say() { printf '\n==> [%s] %s\n' "$(date +%T)" "$*"; }
failed=0
check() { local name=$1; shift; if "$@"; then echo "ok    $name"; else echo "FAIL  $name"; failed=$((failed + 1)); fi; }
until_true() { local end=$((SECONDS + $1)); shift; until "$@" >/dev/null 2>&1; do [ $SECONDS -lt $end ] || return 1; sleep 3; done; }
remove() {
  ic delete --force $VM 2>/dev/null
  ic storage volume delete default $VM-pool 2>/dev/null
  ic storage volume delete default $VM-iso 2>/dev/null
  rm -rf "$WORK/machine"
}
case ${1:-} in --remove) remove; exit 0 ;; --fresh) remove ;; "") ;; *) echo "unknown argument: $1" >&2; exit 2 ;; esac
mkdir -p "$WORK"

url=$(installer/talos/install.sh iso) || exit 1
iso=$WORK/$(cut -d/ -f5,6 <<<"$url" | tr / -).iso
[ -s "$iso" ] || { say "Fetching Talos's ISO"; curl -fsSL -o "$iso.new" "$url" && mv "$iso.new" "$iso" || exit 1; }
if ! ic info $VM >/dev/null 2>&1; then
  say "An empty VM, $VM, boots the ISO"
  ic init $VM --empty --vm -c limits.cpu=8 -c limits.memory=14GiB -c security.secureboot=false -d root,size=60GiB >/dev/null || exit 1
  # The disk first: empty, it is passed over for the ISO; with Talos on it,
  # the VM boots from it.
  ic config device set $VM root boot.priority=20
  ic storage volume import default "$iso" $VM-iso --type=iso >/dev/null || exit 1
  ic config device add $VM iso disk pool=default source=$VM-iso boot.priority=10 >/dev/null
  ic storage volume create default $VM-pool --type=block size=40GiB >/dev/null
  ic config device add $VM pool disk pool=default source=$VM-pool >/dev/null
fi
[ "$(ic list $VM -c s -f csv)" = RUNNING ] || ic start $VM
# Incus knows a VM without its agent only by what its DHCP gave its MAC.
mac=$(ic config get $VM volatile.eth0.hwaddr)
address() { ic network list-leases incusbr0 -f csv | awk -F, -v m="$mac" 'tolower($2) == tolower(m) && $3 ~ /^[0-9.]+$/ { print $3; exit }'; }
until_true 300 bash -c "$(declare -f ic address); mac=$mac; [ -n \"\$(address)\" ]" || { echo "$VM got no address" >&2; exit 1; }
node=$(address)
say "$VM is at $node"

printf 'DOMAIN=%s\nADMIN_EMAIL=admin@%s\nREGISTRY_MIRROR=https://mirror.gcr.io\nSCAN_IMAGES=off\n' "$DOMAIN" "$DOMAIN" > "$WORK/answers.env"
installer/talos/install.sh --answers "$WORK/answers.env" --node "$node" --name aldershot \
  --system-disk incus_root --pool-disk incus_pool --work "$WORK/machine" 2>&1 | sed -u 's/AGE-SECRET-KEY-[A-Z0-9]*/(the recovery key)/'
[ "${PIPESTATUS[0]}" = 0 ] || { echo "FAIL  the install"; exit 1; }

export KUBECONFIG=$WORK/machine/kubeconfig TALOSCONFIG=$WORK/machine/talosconfig PATH=$WORK/machine/bin:$PATH
tc() { talosctl --nodes "$node" --endpoints "$node" "$@"; }
g() { kubectl --namespace garrison "$@"; }
ca=$WORK/machine/ca/ca.crt
at() { local host=$1 path=$2; shift 2; curl -sS --max-time 15 --cacert "$ca" --resolve "$host:443:$node" "$@" "https://$host$path"; }
code() { [ "$(at "$1" "$2" -o /dev/null -w '%{http_code}')" = "$3" ]; }
in_zfs() { g exec daemonset/zfs --container zfs -- "$@"; }
host_zfs() { in_zfs nsenter -t 1 -m -- "$@"; }
all_ready() {
  g get pods --output json | python3 -c '
import json,sys
# Ended ones are of before a restart: new ones took their place.
bad=[p["metadata"]["name"] for p in json.load(sys.stdin)["items"] if p["status"]["phase"] in ("Running", "Pending") and not all(c["ready"] for c in p["status"].get("containerStatuses") or [{"ready": False}])]
print(" ".join(bad)); sys.exit(1 if bad else 0)'
}
stands() {
  check "every pod of the platform is ready"   until_true 900 all_ready
  check "Keycloak answers, over TLS its CA signed" until_true 300 code keycloak.garrison.$DOMAIN /realms/garrison/.well-known/openid-configuration 200
  check "the Git server answers"               until_true 120 code git.garrison.$DOMAIN /v1/health 200
  check "Grafana answers"                      until_true 120 code grafana.garrison.$DOMAIN /api/health 200
  check "the app wants a sign-in"              bash -c '[[ $1 =~ ^(302|401)$ ]]' _ "$(at app.garrison.$DOMAIN / -o /dev/null -w '%{http_code}')"
}
echo "# the platform on Talos"
no_pod() { ! kubectl get namespace garrison-installer >/dev/null 2>&1; }
check "the installer's pod, which may do anything, is gone" until_true 120 no_pod
stands
applied() { [ "$(g exec deployment/deployer -- garrison applied | wc -l)" -ge 13 ]; }
check "the deployer has applied every stack"   until_true 600 applied
check "its image is one its own build pushed"  bash -c '[[ $1 == git.*/garrison/control-plane:* && $1 != *:bootstrap ]]' _ "$(g get deployment deployer -o jsonpath='{.spec.template.spec.containers[0].image}')"
check "the platform's data are datasets of the pool" bash -c '[ "$(grep -cE "^garrison/system/(postgres|git|registry|traefik)[[:space:]]+yes" <<<"$1")" = 4 ]' _ "$(host_zfs zfs list -H -o name,mounted)"

echo "# who reaches whom: Talos's flannel enforces the NetworkPolicies"
reaches() { # NAMESPACE LABELS HOST PORT
  kubectl get namespace "$1" >/dev/null 2>&1 || kubectl create namespace "$1" >/dev/null
  kubectl --namespace "$1" run "probe-$RANDOM" --rm -i --quiet --restart=Never --image=busybox:1.38 --labels="$2" \
    --overrides='{"spec":{"automountServiceAccountToken":false}}' -- nc -z -w 3 "$3" "$4" >/dev/null 2>&1
}
no() { ! "$@"; }
check "a stranger's pod does not reach Postgres" no reaches garrison-check a=b postgres.garrison.svc.cluster.local 5432
check "nor the Git server"                     no reaches garrison-check a=b git.garrison.svc.cluster.local 3000
check "a build reaches the Git server"         reaches garrison-builds garrison.build=probe git.garrison.svc.cluster.local 3000
check "and BuildKit"                           reaches garrison-builds garrison.build=probe garrison-buildkit 1234
check "but not Postgres"                       no reaches garrison-builds garrison.build=probe postgres.garrison.svc.cluster.local 5432
check "everyone reaches the installation's names" reaches garrison-check a=b git.garrison.$DOMAIN 443

echo "# what agents and apps need of the machine"
kubectl --namespace garrison-check delete pod gvisor --ignore-not-found --wait >/dev/null
kubectl --namespace garrison-check run gvisor --image=busybox:1.38 --restart=Never --overrides='{"spec":{"runtimeClassName":"gvisor"}}' -- uname -r >/dev/null
in_gvisor() { kubectl --namespace garrison-check logs gvisor | grep -qi gvisor; }
check "a pod runs under gVisor"                until_true 180 in_gvisor
check "the zfs pod has rsync"                  in_zfs sh -c 'command -v rsync >/dev/null'
snapped() { host_zfs zfs list -H -t snapshot -o name | grep -q '^garrison/system/postgres@autosnap_'; }
check "Sanoid takes snapshots"                 until_true 600 snapped

echo "# the machine restarts"
g exec -i deployment/postgres -- psql -U postgres -d garrison -c "CREATE TABLE IF NOT EXISTS talos_check (v int); DELETE FROM talos_check; INSERT INTO talos_check VALUES (42)" >/dev/null
boot=$(tc read /proc/sys/kernel/random/boot_id)
tc reboot --wait=false >/dev/null 2>&1
rebooted() { local b; b=$(tc read /proc/sys/kernel/random/boot_id 2>/dev/null) && [ -n "$b" ] && [ "$b" != "$boot" ]; }
check "it is back"                             until_true 600 rebooted
sleep 30
stands
kept() { [ "$(g exec -i deployment/postgres -- psql -U postgres -d garrison -tAc 'SELECT v FROM talos_check')" = 42 ]; }
check "the database has its data"              until_true 120 kept
check "on the pool, not in an empty folder"    bash -c '[ "$(grep -cE "^garrison/system/(postgres|git|registry|traefik)[[:space:]]+yes" <<<"$1")" = 4 ]' _ "$(host_zfs zfs list -H -o name,mounted)"
echo "# a power loss that leaves the deployer's files empty, as XFS may"
g scale deployment deployer --replicas 0 >/dev/null
no_deployer() { [ -z "$(g get pods --selector app=deployer --field-selector status.phase=Running --output name)" ]; }
check "the deployer is stopped"                until_true 120 no_deployer
in_zfs sh -ec 'cd /proc/1/root/var/lib/garrison/deployer; for f in applied.json claims.json repos/grafana/.git/index; do [ -s "$f" ] && : > "$f"; done; sync'
check "its files are empty"                    [ $? = 0 ]
ic restart --force $VM
check "the machine is back"                    until_true 300 kubectl --request-timeout=5s get --raw /readyz
until_true 120 g scale deployment deployer --replicas 1
check "the deployer deploys everything again"  until_true 600 applied
lost() { [ -n "$(g exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT 1 FROM events WHERE title LIKE '%lost its state%'")" ]; }
check "and the feed says why"                  until_true 120 lost
stands
kubectl delete namespace garrison-check --wait=false >/dev/null 2>&1
echo
[ $failed = 0 ] && echo "all checks passed" || echo "$failed check(s) failed"
[ $failed = 0 ]
