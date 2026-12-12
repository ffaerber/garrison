#!/usr/bin/env bash
# experiments/k3s.sh [--remove]: an Incus VM exp-k3s with Ubuntu 26.04 and
# k3s as Garrison sets it up (crun by default, gVisor as runsc, a ZFS pool
# garrison on a second disk), without Garrison; then checks.sh on it.
# docs/appliance.md, "First: two experiments".
. "$(dirname "$0")/lib.sh"
VM=exp-k3s
[ "${1:-}" = --remove ] && { remove $VM; exit 0; }
tools

if ! ic info $VM >/dev/null 2>&1; then
  say "making $VM"
  ic init images:ubuntu/26.04/cloud $VM --vm -c limits.cpu=8 -c limits.memory=12GiB -d root,size=40GiB >/dev/null || exit 1
  data_disk $VM 20GiB
  ic start $VM
fi
until_true 300 ic exec $VM -- cloud-init status --wait || { echo "$VM did not come up" >&2; exit 1; }

say "k3s, gVisor, crun and ZFS in $VM"
ic exec $VM -- env K3S_VERSION="$K3S_VERSION" bash -euc '
export DEBIAN_FRONTEND=noninteractive
grep -qwE "svm|vmx" /proc/cpuinfo && echo "nested virtualization: yes" || echo "nested virtualization: NO"
command -v zpool >/dev/null || { apt-get update -qq && apt-get install -y -qq zfsutils-linux crun gpg curl >/dev/null; }
zpool list garrison >/dev/null 2>&1 || zpool create -f -m none garrison /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data
if ! command -v runsc >/dev/null; then
  curl -fsSL https://gvisor.dev/archive.key | gpg --batch --yes --dearmor -o /usr/share/keyrings/gvisor-archive-keyring.gpg
  echo "deb [arch=amd64 signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main" > /etc/apt/sources.list.d/gvisor.list
  apt-get update -qq && apt-get install -y -qq runsc >/dev/null
fi
t=/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.tmpl
mkdir -p "$(dirname $t)" /etc/rancher/k3s
printf "%s\n\n%s\n%s\n" "{{ template \"base\" . }}" "[plugins.\"io.containerd.cri.v1.runtime\".containerd.runtimes.runsc]" "  runtime_type = \"io.containerd.runsc.v1\"" > $t
printf "default-runtime: crun\nwrite-kubeconfig-mode: \"600\"\ndisable: [traefik]\n" > /etc/rancher/k3s/config.yaml
command -v k3s >/dev/null || curl -fsSL https://get.k3s.io | INSTALL_K3S_VERSION=$K3S_VERSION sh - >/dev/null
' || exit 1

ip=$(vm_ip $VM)
ic exec $VM -- cat /etc/rancher/k3s/k3s.yaml | sed "s/127.0.0.1/$ip/" > "$BIN/$VM.kubeconfig"
chmod 600 "$BIN/$VM.kubeconfig"
export KUBECONFIG=$BIN/$VM.kubeconfig
until_true 300 kubectl wait --for=condition=Ready node --all --timeout=5s || { echo "k3s is not ready" >&2; exit 1; }
# k3s's own default StorageClass gives way to ZFS (checks.sh makes it).
kubectl annotate storageclass local-path storageclass.kubernetes.io/is-default-class=false --overwrite >/dev/null
exec "$EXP/checks.sh" "$VM"
