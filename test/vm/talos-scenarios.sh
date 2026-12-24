#!/usr/bin/env bash
# test/vm/talos-scenarios.sh [SCENARIO...]: scenarios of the tree
# (test/e2e/scenarios/), run on the Talos machine test/vm/talos.sh installed,
# one after another; `setup login crud` without arguments. They are written
# for a shell on the machine, which Talos has not: they run in the installer's
# pod (installer/talos/install.sh), which is in the machine's namespaces and
# has zfs, kubectl and garrison, with stand-ins for the few commands of
# Ubuntu they use.
#
# setup comes first on a new machine: it makes the first root admin, and the
# test people with it. The LLM is that of steps.sh: PROVIDERS and
# DEFAULT_MODEL of .env. Scenarios with a browser (test/ui/) do not run here.
# Logs: bin/talos/<scenario>.log.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
WORK=$PWD/bin/talos
export KUBECONFIG=$WORK/machine/kubeconfig PATH=$WORK/machine/bin:$PATH
[ -s "$KUBECONFIG" ] || { echo "no Talos machine: run test/vm/talos.sh first" >&2; exit 1; }
pod() { kubectl --namespace garrison-installer exec -i installer -- "$@"; }
# The pod goes once Garrison is installed: installing over it, as an admin may
# at any time, brings it back, to be kept.
pod true 2>/dev/null || {
  echo "==> [$(date +%T)] installing over it, for the pod the scenarios run in (log: bin/talos/again.log)"
  node=$(kubectl get nodes --output 'jsonpath={.items[0].status.addresses[?(@.type=="InternalIP")].address}')
  KEEP_POD=1 installer/talos/install.sh --answers "$WORK/answers.env" --node "$node" --name aldershot \
    --system-disk incus_root --pool-disk incus_pool --work "$WORK/machine" > "$WORK/again.log" 2>&1 ||
    { tail -n 5 "$WORK/again.log"; echo "FAIL  installing over it"; exit 1; }
}
setting() { sed -n "s/^$1=//p" .env 2>/dev/null | tail -n1 | sed "s/^[\"']//; s/[\"']\$//"; }
providers=$(setting PROVIDERS) default=$(setting DEFAULT_MODEL)
[ -n "$providers" ] || { providers=local=http://GATEWAY:11434/v1; default=${default:-local/gpt-oss:20b}; }

# The checkout, as steps.sh puts it into a VM: tracked and new files, never
# ignored ones such as .env.
{ git ls-files -co --exclude-standard | while read -r f; do [ -e "$f" ] && echo "$f"; done; echo bin/garrison; } |
  tar -c -T - | pod sh -ec 'rm -rf /root/garrison; mkdir -p /root/garrison; tar -C /root/garrison -xf -'
pod sh -ec '
  until apk add --no-cache iproute2 py3-yaml jq findutils procps busybox-extras netcat-openbsd >/dev/null; do sleep 5; done
  install -m 755 /root/garrison/bin/garrison /usr/local/bin/garrison
  # systemctl: Sanoid, whose timer is a container of the zfs pod here; no
  # other unit is on a machine of Talos.
  cat > /usr/local/bin/systemctl <<"SH"
#!/bin/sh
s="kubectl --namespace garrison exec daemonset/zfs --container snapshots --"
case "$*" in
  "is-active sanoid.timer") $s pgrep -f snapshots.sh >/dev/null ;;
  "start sanoid.service") $s env PATH=/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin sanoid --take-snapshots --force-update ;;
  *) exit 1 ;;
esac
SH
  # hostname -I: the addresses of the machine, whose network this pod has.
  cat > /usr/local/bin/hostname <<"SH"
#!/bin/sh
[ "${1:-}" = -I ] || exec /bin/hostname "$@"
ip -4 -o addr show scope global | awk "{ split(\$4, a, \"/\"); if (\$2 !~ /^(cni|flannel|veth)/) printf \"%s \", a[1] } END { print \"\" }"
SH
  chmod 755 /usr/local/bin/systemctl /usr/local/bin/hostname
  mkdir -p /garrison
  # Paths of the machine as Ubuntu has them.
  ln -sfn /proc/1/root/var/garrison /garrison/pool
  mkdir -p -m 700 /etc/garrison
  [ -s /etc/garrison/llm-api-key ] || (umask 077; printf providers > /etc/garrison/llm-api-key)' || exit 1

rc=0
for s in "${@:-setup login crud}"; do for s in $s; do
  if [ "$s" = setup ]; then
    for p in $providers; do
      name=${p%%=*} var=$(tr 'a-z-' 'A-Z_' <<<"${p%%=*}")_API_KEY
      key=$(setting "$var"); [ -n "$key" ] || [ "$name" != ollama-cloud ] || key=$(setting OLLAMA_API_KEY)
      # On stdin, never on a command line.
      [ -z "$key" ] || printf '%s' "$key" | pod sh -ec 'umask 077; mkdir -p /etc/garrison/test-provider-keys; cat > "/etc/garrison/test-provider-keys/$0"' "$name"
    done
  fi
  echo "==> [$(date +%T)] $s (log: bin/talos/$s.log)"
  pod env GARRISON_HOST=talos SETUP_PROVIDERS="$providers" SETUP_DEFAULT="$default" WAIT_READY=600 \
    bash -c 'cd /root/garrison && test/e2e/smoke.sh "$0"' "$s" > "$WORK/$s.log" 2>&1 || rc=1
  [ "$s" != setup ] || pod bash -c 'cd /root/garrison && test/e2e/add-test-users.sh' >> "$WORK/$s.log" 2>&1 || { echo "FAIL  the test people were not added" >> "$WORK/$s.log"; rc=1; }
  grep -E "^FAIL" -A3 "$WORK/$s.log"
  grep -E "^(all checks passed|[0-9]+ check)" "$WORK/$s.log" || echo "did not end"
done; done
exit $rc
