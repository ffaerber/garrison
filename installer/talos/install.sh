#!/usr/bin/env bash
# installer/talos/install.sh: installs Garrison on a machine that runs Talos
# Linux (docs/talos.md). Talos has no shell and no packages: this runs on
# another computer (Linux, with curl, python3 and openssl), sets the machine
# up through Talos's API, and then runs Garrison's own installer, install.sh,
# in a pod on it.
#
#   installer/talos/install.sh --answers FILE --node ADDRESS \
#       --system-disk ID [--pool-disk ID | --system-size 60GiB] [--name NAME] [--work DIR]
#   installer/talos/install.sh --join DIR --node ADDRESS --name NAME \
#       --system-disk ID [--pool-disk ID | --system-size 60GiB]
#   installer/talos/install.sh iso          prints the address of the ISO to boot
#
# ADDRESS is the machine's, which Talos's console shows once it booted from
# that ISO. ID is a disk's name in /dev/disk/by-id, or its end; what the disks
# hold is lost. Without --pool-disk the pool goes on the system's disk, on what
# --system-size leaves of it: one disk is enough, but installing Talos anew
# then takes the data with it. Files the answers name (ACME_DNS_ENV,
# ACME_ROOTS) are this computer's, by default beside FILE. DIR (./garrison-<NAME>) gets the machine's keys: whoever has
# them commands it, so keep them safe, and keep them, as nothing else does.
#
# --join has the machine at ADDRESS join the Garrison whose keys are in DIR
# (docs/nodes.md), booted from the ISO like a first one. It asks that one's
# main machine for its present configuration, and makes of it one for a machine
# that runs apps, without the keys that command the others. Once the machine
# is there, the deployer makes its pool.
#
# Safe to run again: every step looks at what is there. So other answers, such
# as certificates from Let's Encrypt, go to a machine that runs already, also
# to one of the install image: DIR is what its page gave to download, with
# its answers.env, and --system-disk is not needed then.
#
# Garrison's install image runs it on the machine itself, in parts
# (installer/image, control-plane/cmd/garrison-setup), IMAGE_PART:
#   machine    sets up Talos on the disk, which restarts the machine; what the
#              rest needs goes along in Talos's configuration (image.py)
#   platform   after the restart: Kubernetes and Garrison, and into DIR what
#              is to be kept
#   finish     the machine forgets the setup's files and keys
# with INSTALL_IMAGE and SCHEMATIC_ID, as the image brings Talos's installer.
# With --join first `check`, which stops before anything changes, then `machine`: Talos comes from the Image Factory then, as the
# main machine runs it, and nothing of the setup goes along.
set -euo pipefail
IMAGE_PART=${IMAGE_PART:-}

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

schematic=${SCHEMATIC_ID:-}
[ -n "$schematic" ] || schematic=$(curl -fsS -X POST --data-binary "$SCHEMATIC" https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])') ||
  fail "Talos's Image Factory (factory.talos.dev) does not answer"
if [ "${1:-}" = schematic ]; then echo "$schematic"; exit 0; fi
if [ "${1:-}" = iso ]; then
  echo "https://factory.talos.dev/image/$schematic/$TALOS_VERSION/metal-amd64.iso"
  exit 0
fi

ANSWERS= JOIN= NODE= SYSTEM_DISK= POOL_DISK= SYSTEM_SIZE=60GiB NAME= WORK=
while [ $# -gt 0 ]; do
  case $1 in
    --answers) ANSWERS=${2:-} ;; --join) JOIN=${2:-} ;; --node) NODE=${2:-} ;; --name) NAME=${2:-} ;; --work) WORK=${2:-} ;;
    --system-disk) SYSTEM_DISK=${2:-} ;; --pool-disk) POOL_DISK=${2:-} ;; --system-size) SYSTEM_SIZE=${2:-} ;;
    *) fail "unknown argument: $1" ;;
  esac
  shift 2
done
[ -n "$JOIN" ] || [ -r "$ANSWERS" ] || fail "--answers FILE: the answers, as install.sh takes them (test/answers)"
[ -n "$NODE" ] || fail "--node ADDRESS: the machine's address, which its console shows"
[ -n "$SYSTEM_DISK" ] || [ -z "$WORK" ] || [ ! -s "$WORK/machine.yaml" ] || SYSTEM_DISK=as-installed
[[ $SYSTEM_DISK =~ ^[A-Za-z0-9._:-]+$ ]] || fail "--system-disk ID: the disk Talos is installed on, by its name in /dev/disk/by-id"
[[ $POOL_DISK =~ ^[A-Za-z0-9._:-]*$ ]] || fail "--pool-disk ID: the disk for the ZFS pool, by its name in /dev/disk/by-id"
[ "$SYSTEM_DISK" != "$POOL_DISK" ] || fail "--pool-disk is the system's disk: leave it out, and the pool gets the rest of that"
[[ $SYSTEM_SIZE =~ ^[0-9]+GiB$ ]] || fail "--system-size 60GiB: how much of its disk Talos may take, if the pool is on it too"
name_ok() { [[ $1 =~ ^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || fail "--name $1: lowercase letters, digits and hyphens, starting with a letter"; }
fetch() { curl -fsSL -o "$WORK/bin/$1.new" "$2" && chmod 700 "$WORK/bin/$1.new" && mv "$WORK/bin/$1.new" "$WORK/bin/$1"; }
# tools: talosctl and kubectl, in WORK/bin. The image has them already.
tools() {
  mkdir -p "$WORK/bin"
  [ -n "$IMAGE_PART" ] || [ "$("$WORK/bin/talosctl" version --client --short 2>/dev/null | awk '/Talos/ { print $2 }')" = "$TALOS_VERSION" ] ||
    fetch talosctl "https://github.com/siderolabs/talos/releases/download/$TALOS_VERSION/talosctl-linux-amd64" || fail "cannot fetch talosctl"
  [ -n "$IMAGE_PART" ] || [ -x "$WORK/bin/kubectl" ] || fetch kubectl "https://dl.k8s.io/release/$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/amd64/kubectl" ||
    fail "cannot fetch kubectl"
}
# machine_patch: what every machine of Garrison's has besides, on top of
# config.py: ZFS's module; user namespaces, without which gVisor cannot start
# its file server; inotify instances for a few dozen pods.
machine_patch() {
  cat <<YAML
machine:
  kernel: { modules: [{ name: zfs }] }
  sysctls:
    user.max_user_namespaces: "11255"
    fs.inotify.max_user_instances: "8192"
    fs.inotify.max_user_watches: "524288"
YAML
}

# ---------- another machine for a Garrison that runs ----------
if [ -n "$JOIN" ]; then
  [ -s "$JOIN/talosconfig" ] && [ -s "$JOIN/machine.yaml" ] || fail "--join $JOIN: the folder of the main machine's keys, with its talosconfig and machine.yaml"
  [ -n "$NAME" ] || fail "--name NAME: the new machine's name"
  name_ok "$NAME"
  umask 077
  WORK=$(cd "$JOIN" && pwd)
  joining=$(mktemp -d)
  trap 'rm -rf "$joining"' EXIT
  export PATH=$WORK/bin:$PATH TALOSCONFIG=$WORK/talosconfig KUBECONFIG=$joining/kubeconfig
  tools
  main=$(python3 "$ROOT/installer/talos/join.py" address "$WORK/machine.yaml") || fail "$WORK/machine.yaml does not say the main machine's address"
  [ "$main" != "$NODE" ] || fail "--node $NODE is the main machine itself"
  mc() { talosctl --nodes "$main" --endpoints "$main" "$@"; }
  say "Asking the main machine, $main"
  until_true 60 mc version || fail "the main machine does not answer at $main: does it run, and is this machine on its network?"
  mc get machineconfig v1alpha1 --output 'jsonpath={.spec}' > "$joining/main.yaml" || fail "the main machine did not give its configuration"
  mc kubeconfig --force "$KUBECONFIG" || fail "the main machine did not give its Kubernetes's keys"
  names=$(kubectl get nodes --output 'jsonpath={.items[*].metadata.name}') || fail "the main machine's Kubernetes does not answer"
  [[ " $names " != *" $NAME "* ]] || fail "a machine is called $NAME already (there are: $names): choose another name"
  version=$(mc version --short | awk '/Server:/ { s = 1 } s && /Tag:/ { print $2; exit }')
  [[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "the main machine does not say which Talos it runs: $version"
  say "The configuration of $NAME, with Talos $version as on the main machine"
  talosctl gen secrets --from-controlplane-config "$joining/main.yaml" --output-file "$joining/secrets.yaml" --force >/dev/null 2>&1 || fail "the main machine's configuration cannot be read"
  machine_patch > "$joining/patch.yaml"
  python3 "$ROOT/installer/talos/join.py" ca "$joining/main.yaml" > "$joining/ca.crt"
  talosctl gen config "$(python3 "$ROOT/installer/talos/join.py" cluster "$joining/main.yaml")" "https://$main:6443" --with-secrets "$joining/secrets.yaml" \
    --kubernetes-version "$(python3 "$ROOT/installer/talos/join.py" kubernetes "$joining/main.yaml")" --install-image "factory.talos.dev/metal-installer/$schematic:$version" \
    --config-patch @"$joining/patch.yaml" --talos-version "$version" --output-types worker --output "$joining/worker.yaml" --force >/dev/null 2>&1 || fail "talosctl made no configuration"
  python3 "$ROOT/installer/talos/config.py" --worker "${POOL_DISK:-system}" "$joining/worker.yaml" "$NAME" "$main" "$(python3 "$ROOT/installer/talos/join.py" registry "$joining/main.yaml")" \
    "$SYSTEM_DISK" "$joining/ca.crt" $([ -n "$POOL_DISK" ] || echo "$SYSTEM_SIZE") > "$joining/machine.yaml"
  # On the page, a person has said that what the disk holds may go.
  [ -z "$IMAGE_PART" ] || sed -i 's/^\( *\)wipe: false\b/\1wipe: true/' "$joining/machine.yaml"
  # The page empties the disks only now that all of the above is known.
  [ "$IMAGE_PART" != check ] || exit 0
  until_true 120 talosctl --nodes "$NODE" --endpoints "$NODE" get disks --insecure || fail "no Talos waits for its configuration at $NODE: boot the machine from the ISO ('$0 iso')"
  say "Talos installs itself on $SYSTEM_DISK and restarts"
  talosctl --nodes "$NODE" --endpoints "$NODE" apply-config --insecure --file "$joining/machine.yaml" || fail "Talos did not take its configuration"
  [ -z "$IMAGE_PART" ] || exit 0
  say "Waiting for $NAME to join"
  until_true 1200 kubectl wait --for=condition=Ready "node/$NAME" --timeout=5s || fail "$NAME has not joined after 20 minutes: its screen says why"
  say "$NAME is a machine of this Garrison. Its pool is made in the next minutes: the feed says so, and the Storage page lists it."
  exit 0
fi

# shellcheck disable=SC1090
answer() { (set +u; . "$ANSWERS"; printf '%s' "${!1:-}"); }
DOMAIN=$(answer DOMAIN)
[ -n "$DOMAIN" ] || fail "the answers must set DOMAIN"
# beside NAME: the file the answer NAME names, or nothing.
beside() {
  local f; f=$(answer "$1")
  case $f in ""|/*) ;; *) f=$(cd "$(dirname "$ANSWERS")" && pwd)/$f ;; esac
  [ -z "$f" ] || [ -r "$f" ] || fail "cannot read $1 $f"
  printf '%s' "$f"
}
ACME_DNS_ENV= ACME_ROOTS=
if [ "$(answer TLS_MODE)" = letsencrypt ]; then
  [ -n "$(answer ACME_DNS_PROVIDER)" ] || fail "TLS_MODE=letsencrypt needs ACME_DNS_PROVIDER, the DNS provider's name as Traefik knows it (e.g. namecheap)"
  ACME_DNS_ENV=$(beside ACME_DNS_ENV)
  ACME_ROOTS=$(beside ACME_ROOTS)
fi
[ -n "$NAME" ] || NAME=$(answer MACHINE_NAME)
[ -n "$NAME" ] || NAME=garrison
name_ok "$NAME"
[ -x "$ROOT/bin/garrison" ] || fail "bin/garrison is missing: run 'make build' first"
WORK=${WORK:-$PWD/garrison-$NAME}
umask 077
mkdir -p "$WORK/bin"
WORK=$(cd "$WORK" && pwd)
export PATH=$WORK/bin:$PATH TALOSCONFIG=$WORK/talosconfig KUBECONFIG=$WORK/kubeconfig

say "Talos $TALOS_VERSION's tools, in $WORK/bin"
tools
tc() { talosctl --nodes "$NODE" --endpoints "$NODE" "$@"; }

if [ "$IMAGE_PART" = finish ]; then
  say "The machine forgets the setup's files and keys"
  export KUBECONFIG=$WORK/kubeconfig
  rm -f /host/var/lib/garrison/etc/sops/recovery-key.txt
  kubectl delete namespace garrison-installer --ignore-not-found --wait=false >/dev/null
  # Last, as this ends the page's service, and this script with it.
  python3 "$ROOT/installer/talos/image.py" forget "factory.talos.dev/metal-installer/$schematic:$TALOS_VERSION" > "$WORK/forget.yaml"
  tc patch machineconfig --patch @"$WORK/forget.yaml"
  exit 0
fi

# ---------- the machine ----------
# The installation's own CA is made here: Talos must trust the registry it
# signs before there is one. install.sh finds it and goes on with it.
if [ ! -s "$WORK/ca/ca.key" ]; then
  mkdir -p "$WORK/ca"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
    -subj "/CN=Garrison CA of $DOMAIN" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -keyout "$WORK/ca/ca.key" -out "$WORK/ca/ca.crt" 2>/dev/null
fi
# What the machine trusts its registry with, besides the roots every Talos has,
# Let's Encrypt's among them: the CA, and another ACME server's roots.
cat "$WORK/ca/ca.crt" ${ACME_ROOTS:+"$ACME_ROOTS"} > "$WORK/registry-ca.crt"
new=
if [ "$IMAGE_PART" != platform ] && [ ! -s "$WORK/machine.yaml" ]; then
  new=1
  say "The machine's configuration: $WORK/machine.yaml"
  { machine_patch; echo "  certSANs: [$NODE]"; } > "$WORK/patch.yaml"
  talosctl gen config "$NAME" "https://$NODE:6443" --install-image "${INSTALL_IMAGE:-factory.talos.dev/metal-installer/$schematic:$TALOS_VERSION}" \
    --config-patch @"$WORK/patch.yaml" --output "$WORK/generated" --force >/dev/null
  cp "$WORK/generated/talosconfig" "$TALOSCONFIG"
  python3 "$ROOT/installer/talos/config.py" "$WORK/generated/controlplane.yaml" "$NAME" "$NODE" "git.garrison.$DOMAIN" "$SYSTEM_DISK" "$WORK/registry-ca.crt" $([ -n "$POOL_DISK" ] || echo "$SYSTEM_SIZE") > "$WORK/machine.yaml.new"
  # On the page, a person has said that what the disk holds may go.
  [ -z "$IMAGE_PART" ] || sed -i 's/^\( *\)wipe: false\b/\1wipe: true/' "$WORK/machine.yaml.new"
  [ -z "$IMAGE_PART" ] || python3 "$ROOT/installer/talos/image.py" keep "$WORK" "$NAME" "$NODE" "$DOMAIN" "$SYSTEM_DISK" "$POOL_DISK" "$INSTALL_IMAGE" >> "$WORK/machine.yaml.new"
  mv "$WORK/machine.yaml.new" "$WORK/machine.yaml"
  rm -rf "$WORK/generated" "$WORK/patch.yaml"
fi
if [ "$IMAGE_PART" = machine ]; then
  say "Talos installs itself on $SYSTEM_DISK and restarts"
  tc apply-config --insecure --file "$WORK/machine.yaml" || { rm -f "$WORK/machine.yaml"; fail "Talos did not take its configuration"; }
  exit 0
fi
# One installed before may be starting still: it is waited for, not taken for
# a new one.
if [ -s "$KUBECONFIG" ]; then
  until_true 600 tc version || fail "the machine at $NODE, installed before ($WORK), does not answer"
fi
if [ -z "$IMAGE_PART" ] && ! tc version >/dev/null 2>&1; then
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
until_true 600 kubectl wait --for=condition=Ready node --selector node-role.kubernetes.io/control-plane --timeout=5s || fail "Kubernetes is not ready after 10 minutes"

# A machine set up before learns another ACME server's roots now.
if [ -z "$new" ] && [ -n "$ACME_ROOTS" ]; then
  say "The machine trusts the certificates of $(answer ACME_SERVER)"
  python3 -c 'import json, sys
print(json.dumps({"apiVersion": "v1alpha1", "kind": "RegistryTLSConfig", "name": sys.argv[1], "ca": open(sys.argv[2]).read()}))' \
    "git.garrison.$DOMAIN" "$WORK/registry-ca.crt" > "$WORK/roots.yaml"
  tc patch machineconfig --patch @"$WORK/roots.yaml" >/dev/null || fail "Talos did not take the roots in $ACME_ROOTS"
  rm -f "$WORK/roots.yaml"
fi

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
      command: [sh, -ec, "until apk add --no-cache bash coreutils grep sed gawk tar curl ca-certificates git openssl python3 age rsync kubectl containerd-ctr util-linux-misc >/dev/null; do sleep 5; done; touch /ready; exec sleep infinity"]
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
# The files the answers name, where they are in the pod.
acme=
[ -z "$ACME_DNS_ENV" ] || { pod sh -ec 'umask 077; cat > /root/acme-dns.env; :' < "$ACME_DNS_ENV"; acme+=$'\nACME_DNS_ENV=/root/acme-dns.env'; }
[ -z "$ACME_ROOTS" ] || { pod sh -ec 'cat > /root/acme-roots.pem; :' < "$ACME_ROOTS"; acme+=$'\nACME_ROOTS=/root/acme-roots.pem'; }
{ cat "$ANSWERS"; printf '%s\n' "$acme"; } | pod sh -ec 'umask 077; cat > /root/answers.env; :'
# It has every right on the machine and in the cluster: it goes, however this
# ends (KEEP_POD=1, for the tests: test/vm/talos-scenarios.sh).
gone() {
  [ "${KEEP_POD:-}" = 1 ] && return 0
  kubectl delete namespace garrison-installer --wait=false >/dev/null 2>&1
  kubectl delete clusterrolebinding garrison-installer >/dev/null 2>&1
  return 0
}
trap gone EXIT
pod env GARRISON_HOST=talos POOL_DISK="$POOL_DISK" KEEP_RECOVERY_KEY="${IMAGE_PART:+1}" /root/garrison/install.sh --answers /root/answers.env --name "$NAME"
pod rm -f /root/answers.env /root/acme-dns.env /root/acme-roots.pem
if [ -n "$IMAGE_PART" ]; then
  say "What is to be kept, for the download"
  pod cat /etc/garrison/setup-link > "$WORK/setup-link"
  if [ ! -s "$WORK/recovery-key.txt" ]; then
    # It stays on the machine until then, for a power cut before the download.
    pod cat /etc/garrison/sops/recovery-key.txt > "$WORK/recovery-key.txt.new" && mv "$WORK/recovery-key.txt.new" "$WORK/recovery-key.txt"
  fi
  tc get machineconfig v1alpha1 --output 'jsonpath={.spec}' |
    python3 "$ROOT/installer/talos/image.py" clean "factory.talos.dev/metal-installer/$schematic:$TALOS_VERSION" > "$WORK/machine.yaml"
fi
say "Garrison runs on $NAME ($NODE). Keep $WORK: it holds the machine's keys."
