#!/usr/bin/env bash
# installer/talos/install.sh: installs Garrison on a machine that runs Talos
# Linux (docs/talos.md). Talos has no shell and no packages: this runs on
# another computer (Linux, with curl, python3 and openssl), sets the machine
# up through Talos's API, and then runs Garrison's own installer, install.sh,
# in a pod on it.
#
#   installer/talos/install.sh --answers FILE --node ADDRESS \
#       --system-disk ID [--pool-disk ID | --system-size 60GiB] [--name NAME] [--work DIR]
#   installer/talos/install.sh iso          prints the address of the ISO to boot
#
# ADDRESS is the machine's, which Talos's console shows once it booted from
# that ISO. ID is a disk's name in /dev/disk/by-id, or its end; what the disks
# hold is lost. Without --pool-disk the pool goes on the system's disk, on what
# --system-size leaves of it: one disk is enough, but installing Talos anew
# then takes the data with it. DIR (./garrison-<NAME>) gets the machine's keys: whoever has
# them commands it, so keep them safe, and keep them, as nothing else does.
#
# Safe to run again: every step looks at what is there.
set -euo pipefail

TALOS_VERSION=${TALOS_VERSION:-v1.15.0}
LOCAL_PATH_VERSION=v0.0.39   # rancher/local-path-provisioner, as k3s brings one along
# What the machine's image has besides Talos: the pool, the agents' sandboxes,
# and tools for disks. The Image Factory builds it and names it by its content.
# panic=10: a kernel that dies restarts the machine, which leads back from an
# update that does not start (docs/talos.md, "Updating Talos").
SCHEMATIC='customization:
  extraKernelArgs: [panic=10]
  systemExtensions:
    officialExtensions:
      - siderolabs/zfs
      - siderolabs/gvisor
      - siderolabs/util-linux-tools'
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)

say()  { printf '\n==> [%dm%02ds] %s\n' $((SECONDS / 60)) $((SECONDS % 60)) "$*"; }
fail() { printf 'talos/install.sh: %s\n' "$*" >&2; exit 1; }
until_true() { local end=$((SECONDS + $1)); shift; until "$@" >/dev/null 2>&1; do [ $SECONDS -lt $end ] || return 1; sleep 3; done; }

schematic=$(curl -fsS -X POST --data-binary "$SCHEMATIC" https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])') ||
  fail "Talos's Image Factory (factory.talos.dev) does not answer"
if [ "${1:-}" = iso ]; then
  echo "https://factory.talos.dev/image/$schematic/$TALOS_VERSION/metal-amd64.iso"
  exit 0
fi

ANSWERS= NODE= SYSTEM_DISK= POOL_DISK= SYSTEM_SIZE=60GiB NAME= WORK=
while [ $# -gt 0 ]; do
  case $1 in
    --answers) ANSWERS=${2:-} ;; --node) NODE=${2:-} ;; --name) NAME=${2:-} ;; --work) WORK=${2:-} ;;
    --system-disk) SYSTEM_DISK=${2:-} ;; --pool-disk) POOL_DISK=${2:-} ;; --system-size) SYSTEM_SIZE=${2:-} ;;
    *) fail "unknown argument: $1" ;;
  esac
  shift 2
done
[ -r "$ANSWERS" ] || fail "--answers FILE: the answers, as install.sh takes them (test/answers)"
[ -n "$NODE" ] || fail "--node ADDRESS: the machine's address, which its console shows"
[[ $SYSTEM_DISK =~ ^[A-Za-z0-9._:-]+$ ]] || fail "--system-disk ID: the disk Talos is installed on, by its name in /dev/disk/by-id"
[[ $POOL_DISK =~ ^[A-Za-z0-9._:-]*$ ]] || fail "--pool-disk ID: the disk for the ZFS pool, by its name in /dev/disk/by-id"
[ "$SYSTEM_DISK" != "$POOL_DISK" ] || fail "--pool-disk is the system's disk: leave it out, and the pool gets the rest of that"
[[ $SYSTEM_SIZE =~ ^[0-9]+GiB$ ]] || fail "--system-size 60GiB: how much of its disk Talos may take, if the pool is on it too"
# shellcheck disable=SC1090
answer() { (set +u; . "$ANSWERS"; printf '%s' "${!1:-}"); }
DOMAIN=$(answer DOMAIN)
[ -n "$DOMAIN" ] || fail "the answers must set DOMAIN"
[ "$(answer TLS_MODE)" != letsencrypt ] || fail "TLS_MODE=letsencrypt is not supported on Talos yet"
[ -n "$NAME" ] || NAME=$(answer MACHINE_NAME)
[ -n "$NAME" ] || NAME=garrison
[[ $NAME =~ ^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || fail "--name $NAME: lowercase letters, digits and hyphens, starting with a letter"
[ -x "$ROOT/bin/garrison" ] || fail "bin/garrison is missing: run 'make build' first"
WORK=${WORK:-$PWD/garrison-$NAME}
umask 077
mkdir -p "$WORK/bin"
WORK=$(cd "$WORK" && pwd)
export PATH=$WORK/bin:$PATH TALOSCONFIG=$WORK/talosconfig KUBECONFIG=$WORK/kubeconfig

say "Talos $TALOS_VERSION's tools, in $WORK/bin"
fetch() { curl -fsSL -o "$WORK/bin/$1.new" "$2" && chmod 700 "$WORK/bin/$1.new" && mv "$WORK/bin/$1.new" "$WORK/bin/$1"; }
[ "$("$WORK/bin/talosctl" version --client --short 2>/dev/null | awk '/Talos/ { print $2 }')" = "$TALOS_VERSION" ] ||
  fetch talosctl "https://github.com/siderolabs/talos/releases/download/$TALOS_VERSION/talosctl-linux-amd64" || fail "cannot fetch talosctl"
[ -x "$WORK/bin/kubectl" ] || fetch kubectl "https://dl.k8s.io/release/$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/amd64/kubectl" ||
  fail "cannot fetch kubectl"
tc() { talosctl --nodes "$NODE" --endpoints "$NODE" "$@"; }

# ---------- the machine ----------
# The installation's own CA is made here: Talos must trust the registry it
# signs before there is one. install.sh finds it and goes on with it.
if [ ! -s "$WORK/ca/ca.key" ]; then
  mkdir -p "$WORK/ca"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
    -subj "/CN=Garrison CA of $DOMAIN" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -keyout "$WORK/ca/ca.key" -out "$WORK/ca/ca.crt" 2>/dev/null
fi
if [ ! -s "$WORK/machine.yaml" ]; then
  say "The machine's configuration: $WORK/machine.yaml"
  # ZFS's module; user namespaces, without which gVisor cannot start its
  # file server; inotify instances for a few dozen pods.
  cat > "$WORK/patch.yaml" <<YAML
machine:
  certSANs: [$NODE]
  kernel: { modules: [{ name: zfs }] }
  sysctls:
    user.max_user_namespaces: "11255"
    fs.inotify.max_user_instances: "8192"
    fs.inotify.max_user_watches: "524288"
YAML
  talosctl gen config "$NAME" "https://$NODE:6443" --install-image "factory.talos.dev/metal-installer/$schematic:$TALOS_VERSION" \
    --config-patch @"$WORK/patch.yaml" --output "$WORK/generated" --force >/dev/null
  cp "$WORK/generated/talosconfig" "$TALOSCONFIG"
  python3 "$ROOT/installer/talos/config.py" "$WORK/generated/controlplane.yaml" "$NAME" "$NODE" "git.garrison.$DOMAIN" "$SYSTEM_DISK" "$WORK/ca/ca.crt" $([ -n "$POOL_DISK" ] || echo "$SYSTEM_SIZE") > "$WORK/machine.yaml.new"
  mv "$WORK/machine.yaml.new" "$WORK/machine.yaml"
  rm -rf "$WORK/generated" "$WORK/patch.yaml"
fi
# One installed before may be starting still: it is waited for, not taken for
# a new one.
if [ -s "$KUBECONFIG" ]; then
  until_true 600 tc version || fail "the machine at $NODE, installed before ($WORK), does not answer"
fi
if ! tc version >/dev/null 2>&1; then
  # Talos from the ISO waits for its configuration, and takes it from anyone.
  until_true 120 tc get disks --insecure || fail "no Talos waits for its configuration at $NODE: boot the machine from the ISO ('$0 iso')"
  say "Talos installs itself on $SYSTEM_DISK and restarts"
  tc apply-config --insecure --file "$WORK/machine.yaml"
  sleep 20
fi
until_true 900 tc version || fail "Talos did not come back after installing"
# Once: refused when it is done already.
bootstrapped() { local out; out=$(tc bootstrap 2>&1) || grep -qi already <<<"$out"; }
until_true 300 bootstrapped || true
until_true 600 tc kubeconfig --force "$KUBECONFIG" || fail "Kubernetes does not start; see: talosctl -n $NODE dmesg"
say "Waiting for Kubernetes"
until_true 600 kubectl wait --for=condition=Ready node --all --timeout=5s || fail "Kubernetes is not ready after 10 minutes"

until_true 300 kubectl --namespace kube-system rollout status deployment coredns --timeout 60s || fail "the cluster's DNS does not start"

# ---------- what k3s brings along and Talos does not ----------
say "The storage class local-path, below /var"
kubectl get storageclass local-path >/dev/null 2>&1 || {
  curl -fsSL "https://raw.githubusercontent.com/rancher/local-path-provisioner/$LOCAL_PATH_VERSION/deploy/local-path-storage.yaml" |
    sed 's#/opt/local-path-provisioner#/var/lib/garrison/local-path#' | kubectl apply -f - >/dev/null
  kubectl annotate storageclass local-path storageclass.kubernetes.io/is-default-class=true >/dev/null
}

# For the tests, whose machine is kept as it is here (test/vm/vm.sh).
[ "${MACHINE_ONLY:-}" != 1 ] || { say "Talos and Kubernetes run on $NAME ($NODE)"; exit 0; }

# ---------- Garrison ----------
# The installer's pod: install.sh in the machine's namespaces, with the
# tools Ubuntu would have. Its settings and keys are below /var, the only
# place of Talos that keeps anything.
say "The installer's pod"
# One of an earlier run may be going still.
until_true 120 bash -c '[ "$(kubectl get namespace garrison-installer --output "jsonpath={.status.phase}" 2>/dev/null)" != Terminating ]' || true
kubectl get namespace garrison-installer >/dev/null 2>&1 || kubectl create namespace garrison-installer >/dev/null
kubectl create clusterrolebinding garrison-installer --clusterrole cluster-admin --serviceaccount garrison-installer:default \
  --dry-run=client --output yaml | kubectl apply -f - >/dev/null
kubectl --namespace garrison-installer delete pod installer --ignore-not-found --wait >/dev/null
kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: installer, namespace: garrison-installer }
spec:
  hostNetwork: true
  hostPID: true
  dnsPolicy: ClusterFirstWithHostNet
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  containers:
    - name: installer
      image: alpine:3.25
      command: [sh, -ec, "until apk add --no-cache bash coreutils grep sed gawk tar curl git openssl python3 age rsync kubectl containerd-ctr util-linux-misc >/dev/null; do sleep 5; done; touch /ready; exec sleep infinity"]
      securityContext: { privileged: true }
      readinessProbe: { exec: { command: [test, -e, /ready] }, periodSeconds: 2 }
      volumeMounts:
        - { name: garrison, mountPath: /var/lib/garrison }
        - { name: etc, mountPath: /etc/garrison }
        - { name: containerd, mountPath: /run/containerd }
  volumes:
    - { name: garrison, hostPath: { path: /var/lib/garrison, type: DirectoryOrCreate } }
    - { name: etc, hostPath: { path: /var/lib/garrison/etc, type: DirectoryOrCreate } }
    - { name: containerd, hostPath: { path: /run/containerd } }
YAML
kubectl --namespace garrison-installer wait --for=condition=Ready pod/installer --timeout 600s >/dev/null || fail "the installer's pod does not start"
pod() { kubectl --namespace garrison-installer exec -i installer -- "$@"; }
# This checkout, without what is built or fetched here, and its secrets.
tar -C "$ROOT" --exclude=.git --exclude='.env*' --exclude=node_modules --exclude='bin/*.log' --exclude=bin/iso --exclude=bin/traces --exclude=bin/ui-shots -cf - \
    install.sh installer garrison control-plane schemas templates files sandbox ui go.mod go.sum host bin/garrison |
  pod sh -ec 'rm -rf /root/garrison; mkdir -p /root/garrison; tar -C /root/garrison -xf -'
# The `:` keeps the shell there: Kubernetes ends the connection once a program
# closes its own output, as `cat > FILE` does, and the file may be empty.
pod sh -ec 'umask 077; mkdir -p /etc/garrison/ca; [ -s /etc/garrison/ca/ca.key ] || cat > /etc/garrison/ca/ca.key; :' < "$WORK/ca/ca.key"
pod sh -ec '[ -s /etc/garrison/ca/ca.crt ] || cat > /etc/garrison/ca/ca.crt; :' < "$WORK/ca/ca.crt"
pod sh -ec 'umask 077; cat > /root/answers.env; :' < "$ANSWERS"
# It has every right on the machine and in the cluster: it goes, however this
# ends (KEEP_POD=1, for the tests: test/vm/talos-scenarios.sh).
gone() {
  [ "${KEEP_POD:-}" = 1 ] && return 0
  kubectl delete namespace garrison-installer --wait=false >/dev/null 2>&1
  kubectl delete clusterrolebinding garrison-installer >/dev/null 2>&1
  return 0
}
trap gone EXIT
pod env GARRISON_HOST=talos POOL_DISK="$POOL_DISK" /root/garrison/install.sh --answers /root/answers.env --name "$NAME"
pod rm -f /root/answers.env
say "Garrison runs on $NAME ($NODE). Keep $WORK: it holds the machine's keys."
