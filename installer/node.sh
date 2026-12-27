# What every machine of an installation needs, the main one (install.sh) and
# the others that join it (installer/join.sh): packages, k3s with its
# runtimes and registry, the ZFS pool, Sanoid and the registry's hosts entry.
# Sourced; uses say and fail of the script that sources it, and sets nothing
# else of its own but K3S_VERSION.

# k3s's version, the same on every machine.
K3S_VERSION=v1.37.3+k3s1

# apt waits for dpkg's lock instead of failing: on a freshly booted machine
# cloud-init or unattended-upgrades often holds it for a few minutes. The
# timeout covers dpkg's lock but not the package lists' one, which
# `apt-get update` takes: that is retried, for up to 10 minutes.
apt-get() {
  if [ "${1:-}" = update ]; then
    local i
    for i in $(seq 120); do
      command apt-get -o DPkg::Lock::Timeout=600 "$@" 2>/dev/null && return 0
      sleep 5
    done
  fi
  command apt-get -o DPkg::Lock::Timeout=600 "$@"
}

# machine_name_ok NAME: whether NAME may name a machine: a host name of
# lowercase letters, digits and hyphens, starting with a letter, at most 63
# long, as Kubernetes names its node and DNS a host.
machine_name_ok() { [[ $1 =~ ^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$ ]]; }

# machine_name NAME: the machine is called NAME: its host name, and the
# name Garrison knows it by (k3s's node-name, which k3s_node keeps from then
# on). One Garrison knows by another name keeps it here: renaming it is a
# request in garrison/config that a root admin approves, as the apps whose
# data it holds stop for it (docs/nodes.md, "Names").
machine_name() {
  local name=$1 known
  machine_name_ok "$name" ||
    fail "--name $name: a machine's name is lowercase letters, digits and hyphens, starting with a letter, at most 63 long (catterick, node-2)"
  known=$(sed -n 's/^node-name: //p' /etc/rancher/k3s/config.yaml 2>/dev/null || true)
  if [ -n "$known" ] && [ "$known" != "$name" ]; then
    fail "this machine is $known in Garrison. To call it $name, ask for it in garrison/config: machines/renames/$name.yaml with 'from: $known' and 'to: $name' (docs/nodes.md, \"Names\")"
  fi
  [ "$(hostname)" = "$name" ] || hostnamectl set-hostname "$name"
  # Ubuntu names the machine in /etc/hosts too, for sudo and others.
  if grep -q '^127\.0\.1\.1[[:space:]]' /etc/hosts; then
    sed -i -E "s/^127\.0\.1\.1[[:space:]].*/127.0.1.1 $name/" /etc/hosts
  else
    printf '127.0.1.1 %s\n' "$name" >> /etc/hosts
  fi
}

# node_packages [PACKAGE...]: installs what a machine needs, and the given
# packages, and gVisor (runsc) from its own repository.
node_packages() {
  export DEBIAN_FRONTEND=noninteractive
  local need=("$@")
  command -v zfs     >/dev/null || need+=(zfsutils-linux)
  command -v openssl >/dev/null || need+=(openssl)
  command -v curl    >/dev/null || need+=(curl)
  command -v rsync   >/dev/null || need+=(rsync)    # copies a dataset back from a snapshot
  command -v sanoid  >/dev/null || need+=(sanoid)   # scheduled snapshots
  command -v python3 >/dev/null || need+=(python3)
  command -v smartctl >/dev/null || need+=(smartmontools)   # drives' health (garrison/openebs/zfs-metrics.sh)
  command -v gpg     >/dev/null || need+=(gnupg)    # gVisor's repository key
  command -v crun    >/dev/null || need+=(crun)     # the pods' runtime (see k3s_node)
  if [ ${#need[@]} -gt 0 ]; then
    apt-get update -qq
    apt-get install -y -qq "${need[@]}" >/dev/null
  fi
  # gVisor (runsc): the agents' sandboxes run under its kernel in user space,
  # so code an agent runs as root in its sandbox meets gVisor before Linux.
  # From gVisor's own apt repository; Ubuntu has no package of it.
  if ! command -v runsc >/dev/null; then
    say "Installing gVisor"
    local arch; arch=$(dpkg --print-architecture)
    curl -fsSL https://gvisor.dev/archive.key | gpg --batch --yes --dearmor -o /usr/share/keyrings/gvisor-archive-keyring.gpg
    echo "deb [arch=$arch signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main" \
      > /etc/apt/sources.list.d/gvisor.list
    apt-get update -qq
    apt-get install -y -qq runsc >/dev/null
  fi
}

# k3s_node ROLE DOMAIN CA [CONFIG...]: installs k3s as ROLE (server, with
# k3s's own Traefik left out, or agent) with Garrison's settings and the
# given lines of config.yaml, e.g. "server: https://..." for an agent.
# containerd trusts CA (a file) for the registry at git.garrison.DOMAIN. The
# kubelet removes unused images once the system disk is 75% full, down to
# 60% (Kubernetes's defaults: 85 and 80), leaving room for the rest of it
# (docs/storage.md, "Space").
k3s_node() {
  local role=$1 domain=$2 ca=$3; shift 3
  local unit=k3s; [ "$role" = server ] || unit=k3s-agent
  # Every container that watches files (CoreDNS, kubelet's, the apps')
  # takes inotify instances; Ubuntu allows 128 per user, all of root's
  # pods share them, and with a few dozen pods they ran out: CoreDNS then
  # stopped answering for the cluster's own names.
  printf '# Written by the Garrison installer.\nfs.inotify.max_user_instances = 8192\nfs.inotify.max_user_watches = 524288\n' > /etc/sysctl.d/60-garrison-inotify.conf
  sysctl -q -p /etc/sysctl.d/60-garrison-inotify.conf
  mkdir -p /etc/rancher/k3s
  # containerd pulls from the registry at git.garrison.<domain> and trusts the
  # installation's certificate for it. Read when k3s starts.
  local registries
  registries=$(printf '# Written by the Garrison installer; changes are overwritten.\nconfigs:\n  "git.garrison.%s":\n    tls:\n      ca_file: %s\n' "$domain" "$ca")
  local restart=
  if [ "$(cat /etc/rancher/k3s/registries.yaml 2>/dev/null)" != "$registries" ]; then
    printf '%s\n' "$registries" > /etc/rancher/k3s/registries.yaml
    restart=1
  fi
  # Pods run with crun, not k3s's own runc: that runc (1.4.2) puts containers
  # under the AppArmor label cri-containerd.apparmor.d//&unconfined on Ubuntu
  # 26.04, which the profile does not let signal its own processes, so
  # Postgres could not stop its helpers and never started. crun, like
  # Ubuntu's runc, applies the profile as it is. k3s finds crun on the host.
  # The node keeps the name it was installed with, also when the machine's
  # hostname changes (a cloned test VM): a new name would be a new node, and
  # the pods would wait on the old one, unreachable, for minutes.
  local node_name
  node_name=$(sed -n 's/^node-name: //p' /etc/rancher/k3s/config.yaml 2>/dev/null || true)
  [ -n "$node_name" ] || node_name=$(hostname -s)
  # gVisor as a runtime of containerd, runsc, for the agents' sandboxes (the
  # RuntimeClass gvisor, garrison/platform). k3s writes containerd's config
  # from this template when it starts: its own, and this.
  local tmpl=/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.tmpl
  local want='{{ template "base" . }}

[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runsc]
  runtime_type = "io.containerd.runsc.v1"'
  if [ "$(cat "$tmpl" 2>/dev/null)" != "$want" ]; then
    mkdir -p "$(dirname "$tmpl")"
    printf '%s\n' "$want" > "$tmpl"
    restart=1
  fi
  # An NVIDIA GPU with its driver: the container toolkit, whose runtime k3s
  # finds and adds to containerd as nvidia, and a label on the node, where
  # the device plugin (garrison/nvidia) runs and offers nvidia.com/gpu.
  local labels=
  if nvidia_gpu; then
    labels='node-label: ["garrison.io/gpu=nvidia"]'
  fi
  # Images are pulled side by side: one at a time (the kubelet's default),
  # a large image from a slow registry held up every other image, the
  # platform's own too, until the installer gave up.
  local config
  config=$(printf '# Written by the Garrison installer; changes are overwritten.\ndefault-runtime: crun\nnode-name: %s\nkubelet-arg: ["serialize-image-pulls=false", "image-gc-high-threshold=75", "image-gc-low-threshold=60"]\n' "$node_name"; [ -z "$labels" ] || printf '%s\n' "$labels"; [ $# -eq 0 ] || printf '%s\n' "$@")
  if [ "$(cat /etc/rancher/k3s/config.yaml 2>/dev/null)" != "$config" ]; then
    (umask 077; printf '%s\n' "$config" > /etc/rancher/k3s/config.yaml)
    restart=1
  fi
  # An installed k3s reads them when it starts again.
  [ -z "$restart" ] || ! systemctl is-active --quiet "$unit" || systemctl restart "$unit"
  if ! command -v k3s >/dev/null || [ "$(k3s --version | awk 'NR == 1 { print $3 }')" != "$K3S_VERSION" ] || ! systemctl is-enabled --quiet "$unit" 2>/dev/null; then
    say "Installing k3s $K3S_VERSION"
    local exec=$role
    [ "$role" != server ] || exec="server --disable traefik --write-kubeconfig-mode 600"
    curl -fsSL "https://raw.githubusercontent.com/k3s-io/k3s/${K3S_VERSION/+/%2B}/install.sh" -o /tmp/k3s-install.sh
    INSTALL_K3S_VERSION=$K3S_VERSION INSTALL_K3S_EXEC="$exec" sh /tmp/k3s-install.sh >/dev/null
    rm -f /tmp/k3s-install.sh
  fi
}

# nvidia_gpu: whether this machine has an NVIDIA GPU that pods can use,
# installing NVIDIA's container toolkit for it if missing. A GPU without
# its driver is named, and left alone: the driver needs a reboot.
nvidia_gpu() {
  local found= d
  for d in /sys/bus/pci/devices/*; do
    [ "$(cat "$d/vendor" 2>/dev/null)" = 0x10de ] || continue
    case $(cat "$d/class" 2>/dev/null) in 0x03*) found=1 ;; esac
  done
  [ -n "$found" ] || return 1
  if ! command -v nvidia-smi >/dev/null || ! nvidia-smi -L >/dev/null 2>&1; then
    say "This machine has an NVIDIA GPU without its driver: install it (ubuntu-drivers install --gpgpu), reboot, and run the installer again to use it"
    return 1
  fi
  if ! command -v nvidia-container-runtime >/dev/null; then
    say "Installing NVIDIA's container toolkit, for the GPU"
    curl -fsSL https://nvidia.github.io/libnvidia-container/gpgkey | gpg --dearmor --yes -o /usr/share/keyrings/nvidia-container-toolkit.gpg
    curl -fsSL https://nvidia.github.io/libnvidia-container/stable/deb/nvidia-container-toolkit.list |
      sed 's#deb https://#deb [signed-by=/usr/share/keyrings/nvidia-container-toolkit.gpg] https://#' > /etc/apt/sources.list.d/nvidia-container-toolkit.list
    apt-get update && apt-get install -y -qq nvidia-container-toolkit >/dev/null
  fi
}

# zfs_pool POOL DEVICE SIZE [ERASE]: makes the pool POOL on DEVICE, or
# without one on a sparse file of SIZE on the root disk, and its dataset
# ns, which holds the units' data. ERASE, the device's stable name as the
# setup screen had it typed, lets it erase what the device holds first.
zfs_pool() {
  local pool=$1 device=$2 size=$3 erase=${4:-} vdev force=()
  if ! zpool list "$pool" >/dev/null 2>&1; then
    if [ -n "$device" ]; then
      vdev=$device
      if [ -n "$erase" ] && [ "${device##*/}" = "$erase" ]; then
        wipefs -a "$(readlink -f "$device")" >/dev/null
        force=(-f)
      fi
    else
      vdev=/var/lib/garrison/pool.img
      mkdir -p /var/lib/garrison
      [ -e "$vdev" ] || truncate -s "$size" "$vdev"
    fi
    zpool create "${force[@]}" -o ashift=12 -O compression=lz4 -O atime=off -m "/$pool" "$pool" "$vdev"
  fi
  zfs list "$pool/ns" >/dev/null 2>&1 || zfs create "$pool/ns"
  headroom "$pool"
}

# headroom POOL: an empty dataset POOL/reserved holding a tenth of the pool,
# at least 1G, so nothing fills it to the last byte: ZFS needs room even to
# delete. To get out of a full pool, a root admin lowers it (zfs set
# refreservation=1G POOL/reserved), deletes, and sets it back; the
# installer sets it again only where none is (docs/storage.md, "Space").
headroom() {
  local pool=$1 size
  zfs list "$pool/reserved" >/dev/null 2>&1 && return 0
  size=$(( $(zpool list -Hp -o size "$pool") / 10 ))
  [ "$size" -ge 1073741824 ] || size=1073741824
  zfs create -o canmount=off -o mountpoint=none -o refreservation="$size" "$pool/reserved"
}

# every_headroom: headroom on every pool of the machine, as a pool made
# later for apps' data (docs/storage.md) gets it when the installer runs
# again.
every_headroom() {
  local pool
  for pool in $(zpool list -H -o name 2>/dev/null); do
    zfs list "$pool/ns" >/dev/null 2>&1 && headroom "$pool"
  done
  return 0
}

# sanoid_datasets DATASET...: scheduled snapshots of the datasets and all
# below them. Sanoid's timer takes and prunes them every 15 minutes. The
# deployer also snapshots an app before each redeploy, and keeps its own;
# restores use either.
#
# Every other pool's <pool>/ns too: a pool made for apps' data
# (docs/storage.md) is covered once the installer runs again.
sanoid_datasets() {
  mkdir -p /etc/sanoid
  local more
  more=$(zfs list -H -o name -t filesystem -d 1 2>/dev/null | grep -E '^[^/]+/ns$' || true)
  {
    echo "# Written by the garrison installer; changes are overwritten."
    local ds
    for ds in $(printf '%s\n' "$@" $more | awk '!seen[$0]++'); do printf '[%s]\n  use_template = garrison\n  recursive = yes\n\n' "$ds"; done
    cat <<'SANOID'
[template_garrison]
  frequently = 0
  hourly = 24
  daily = 30
  monthly = 6
  yearly = 0
  autosnap = yes
  autoprune = yes
SANOID
  } > /etc/sanoid/sanoid.conf
  # Sanoid caches its list of datasets; without --force-update a new app's
  # datasets would wait for the cache to expire before their first snapshot.
  mkdir -p /etc/systemd/system/sanoid.service.d
  cat > /etc/systemd/system/sanoid.service.d/garrison.conf <<UNIT
[Service]
ExecStart=
ExecStart=/usr/sbin/sanoid --take-snapshots --force-update --verbose
UNIT
  systemctl daemon-reload
  systemctl enable --now sanoid.timer >/dev/null
}

# registry_hosts ROOT: the registry, at git.garrison.<domain>, is used by the
# machine's containerd, which pulls the images (k3s_node), through Traefik on
# the main machine. cloud-init or Multipass may write /etc/hosts anew at
# boot: a unit puts the entry back each time, before k3s starts
# (host/hosts.sh, from ROOT).
registry_hosts() {
  install -D -m 755 "$1/host/hosts.sh" /usr/local/lib/garrison/hosts.sh
  cat > /etc/systemd/system/garrison-hosts.service <<UNIT
[Unit]
Description=Garrison: point the registry's name at the main machine in /etc/hosts
After=local-fs.target cloud-init.service
Before=k3s.service k3s-agent.service

[Service]
Type=oneshot
ExecStart=/usr/local/lib/garrison/hosts.sh

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable garrison-hosts >/dev/null 2>&1
  /usr/local/lib/garrison/hosts.sh >/dev/null
  if [ -d /etc/cloud/cloud.cfg.d ]; then
    printf '# Written by the Garrison installer: keep its /etc/hosts entry.\nmanage_etc_hosts: false\n' > /etc/cloud/cloud.cfg.d/99-garrison.cfg
  fi
}

# import_image: gives k3s's containerd the image on stdin.
import_image() { k3s ctr --namespace k8s.io images import -; }

# cluster_dns RULES: RULES into the settings of k3s's CoreDNS, which reads
# *.override files of this ConfigMap, but only when it starts: its reload
# watches the Corefile alone, and a pod that started before the file reached
# it never rewrites. So a changed ConfigMap restarts it.
cluster_dns() {
  local applied
  applied=$(kubectl --namespace kube-system create configmap coredns-custom --from-literal "garrison.override=$1" --dry-run=client --output yaml | kubectl apply --filename -)
  ! grep -q unchanged <<<"$applied" || return 0
  # k3s deploys CoreDNS on its own, a moment after its API answers.
  for _ in $(seq 120); do
    kubectl --namespace kube-system get deployment coredns >/dev/null 2>&1 && break
    sleep 1
  done
  kubectl --namespace kube-system rollout restart deployment coredns >/dev/null
  kubectl --namespace kube-system rollout status deployment coredns --timeout 300s >/dev/null
}
