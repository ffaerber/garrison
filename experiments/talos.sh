#!/usr/bin/env bash
# experiments/talos.sh [--remove]: an Incus VM exp-talos that boots Talos
# Linux's ISO, with the system extensions Garrison would need (ZFS, gVisor),
# installs it to its disk, and becomes a one-machine Kubernetes cluster run
# only through Talos's API; then a ZFS pool garrison on a second disk, and
# checks.sh on it. docs/appliance.md, "First: two experiments".
. "$(dirname "$0")/lib.sh"
VM=exp-talos
[ "${1:-}" = --remove ] && { remove $VM; exit 0; }
tools
work=$BIN/$VM
mkdir -p "$work"

# The image: Talos's Image Factory builds it with the extensions a
# schematic names, and gives the schematic an ID.
schematic='customization:
  systemExtensions:
    officialExtensions:
      - siderolabs/zfs
      - siderolabs/gvisor
      - siderolabs/util-linux-tools'
id=$(curl -fsS -X POST --data-binary "$schematic" https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])') || exit 1
say "schematic $id"
iso=$work/talos-$TALOS_VERSION.iso
[ -s "$iso" ] || { say "fetching the ISO"; curl -fsSL -o "$iso" "https://factory.talos.dev/image/$id/$TALOS_VERSION/metal-amd64.iso" || exit 1; }

if ! ic info $VM >/dev/null 2>&1; then
  say "making $VM, booting the ISO"
  ic init $VM --empty --vm -c limits.cpu=8 -c limits.memory=12GiB -c security.secureboot=false -d root,size=40GiB >/dev/null || exit 1
  # The disk first: empty, it is passed over for the ISO; once Talos is
  # installed, the VM boots from it.
  ic config device set $VM root boot.priority=20
  ic storage volume import default "$iso" $VM-iso --type=iso >/dev/null || exit 1
  ic config device add $VM iso disk pool=default source=$VM-iso boot.priority=10 >/dev/null
  data_disk $VM 20GiB
  ic start $VM
fi
has_ip() { [ -n "$(vm_ip $VM)" ]; }
until_true 300 has_ip || { echo "$VM got no address" >&2; exit 1; }
ip=$(vm_ip $VM)
say "$VM is at $ip"

export TALOSCONFIG=$work/talosconfig
if [ ! -s "$work/controlplane.yaml" ] || ! grep -q "metal-installer/$id" "$work/controlplane.yaml"; then
  # Talos 1.14 writes the install as a document of its own
  # (UnattendedInstallConfig), with the disk; it takes the image with the
  # extensions from --install-image. The patch loads ZFS and names the
  # machine's address in its API's certificate, which otherwise held only
  # 127.0.0.1 after the configuration was applied; and the pods' and
  # services' ranges of k3s: Talos's default for services, 10.96.0.0/12,
  # holds Incus's 10.98.0.0/24, and etcd found no address of the machine
  # outside it, so it never started.
  cat > "$work/patch.yaml" <<EOF
machine:
  certSANs: [$ip]
  kernel:
    modules:
      - name: zfs
EOF
  talosctl gen config exp "https://$ip:6443" --install-disk /dev/sda --install-image "factory.talos.dev/metal-installer/$id:$TALOS_VERSION" \
    --config-patch @"$work/patch.yaml" --output "$work" --force >/dev/null || exit 1
  # The ranges live in a document of their own (KubeNetworkConfig) in 1.14,
  # which a v1alpha1 patch may not touch.
  sed -i 's|- 10.244.0.0/16|- 10.42.0.0/16|; s|- 10.96.0.0/12|- 10.43.0.0/16|' "$work/controlplane.yaml"
fi
# tc: talosctl, at this machine.
tc() { talosctl --nodes "$ip" --endpoints "$ip" "$@"; }

# Maintenance mode: Talos waits for its configuration, over its API only.
if until_true 30 tc get disks --insecure; then
  say "applying the configuration: Talos installs itself and reboots"
  tc apply-config --insecure --file "$work/controlplane.yaml" || exit 1
  sleep 30
fi
until_true 600 tc version || { echo "Talos did not come back after installing" >&2; exit 1; }
# Bootstrap once etcd waits for it; refused when it is done already.
bootstrapped() { local out; out=$(tc bootstrap 2>&1) || grep -qi "already" <<<"$out"; }
until_true 300 bootstrapped || true
until_true 600 tc kubeconfig --force "$BIN/$VM.kubeconfig" || exit 1
export KUBECONFIG=$BIN/$VM.kubeconfig
until_true 600 kubectl wait --for=condition=Ready node --all --timeout=5s || { echo "Kubernetes is not ready" >&2; exit 1; }
# One machine: pods run on the control plane too (Talos 1.14 taints it, and
# its v1alpha1 key for that clashes with the new documents).
kubectl taint nodes --all node-role.kubernetes.io/control-plane- >/dev/null 2>&1 || true
tc get extensions 2>/dev/null | awk 'NR > 1 { print "      extension " $5 " " $6 }'

# The pool, from a privileged pod in the host's namespaces: Talos has no
# shell, and the ZFS extension's zpool lives on the host.
say "the ZFS pool garrison on /dev/sdb"
kubectl -n kube-system delete pod zpool --ignore-not-found >/dev/null
kubectl -n kube-system apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Pod
metadata: { name: zpool }
spec:
  hostPID: true
  restartPolicy: Never
  containers:
    - name: zpool
      image: alpine:3.22
      securityContext: { privileged: true }
      command: [nsenter, -t, "1", -m, --, sh, -c, "zpool list garrison || zpool create -f -m none garrison /dev/sdb; zpool list garrison"]
EOF
until_true 180 sh -c '[ "$(kubectl -n kube-system get pod zpool -o jsonpath={.status.phase})" = Succeeded ]'
kubectl -n kube-system logs zpool | sed 's/^/      /'
exec "$EXP/checks.sh" "$VM"
