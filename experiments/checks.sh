#!/usr/bin/env bash
# experiments/checks.sh VM: what Garrison would need of a cluster for virtual
# machines, checked on the one KUBECONFIG names (k3s.sh, talos.sh make it):
# gVisor next to it, OpenEBS ZFS LocalPV on the pool garrison, KubeVirt and
# its importer (CDI), and a VM whose disk is a ZFS volume, booted with
# hardware virtualization, with its screen reachable over VNC.
. "$(dirname "$0")/lib.sh"
VM=$1
out=$BIN/$VM
mkdir -p "$out"
k() { kubectl "$@"; }

echo "# gVisor"
k apply -f - >/dev/null <<'EOF'
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata: { name: gvisor }
handler: runsc
---
apiVersion: v1
kind: Namespace
metadata:
  name: exp
  labels: { pod-security.kubernetes.io/enforce: privileged }
EOF
k -n exp delete pod sandbox --ignore-not-found >/dev/null
k -n exp apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Pod
metadata: { name: sandbox }
spec:
  runtimeClassName: gvisor
  restartPolicy: Never
  containers: [{ name: s, image: busybox:1.37, command: [dmesg] }]
EOF
gvisor_ran() { [ "$(k -n exp get pod sandbox -o jsonpath='{.status.phase}')" = Succeeded ] && k -n exp logs sandbox | grep -qi gvisor; }
check "a pod runs under gVisor" until_true 180 gvisor_ran

echo "# OpenEBS ZFS LocalPV"
k apply --server-side -f "https://raw.githubusercontent.com/openebs/zfs-localpv/$ZFS_LOCALPV_VERSION/deploy/zfs-operator.yaml" >/dev/null 2>&1
# Its node plugin keeps encryption keys in /home/keys on the host, which is
# read-only on Talos: under /var, which every machine can write.
k -n kube-system patch daemonset openebs-zfs-localpv-node --type=json \
  -p '[{"op":"replace","path":"/spec/template/spec/volumes/1/hostPath/path","value":"/var/openebs/keys"}]' >/dev/null
k apply -f - >/dev/null <<'EOF'
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: exp-zfs
  annotations: { storageclass.kubernetes.io/is-default-class: "true" }
provisioner: zfs.csi.openebs.io
parameters: { fstype: zfs, poolname: garrison }
volumeBindingMode: WaitForFirstConsumer
allowVolumeExpansion: true
EOF
check "its node plugin runs" until_true 300 k -n kube-system rollout status daemonset/openebs-zfs-localpv-node --timeout=5s

echo "# KubeVirt $KUBEVIRT_VERSION and CDI $CDI_VERSION"
k apply --server-side --force-conflicts -f "https://github.com/kubevirt/kubevirt/releases/download/$KUBEVIRT_VERSION/kubevirt-operator.yaml" >/dev/null
k wait crd kubevirts.kubevirt.io --for=condition=Established --timeout=120s >/dev/null
k apply --server-side --force-conflicts -f "https://github.com/kubevirt/kubevirt/releases/download/$KUBEVIRT_VERSION/kubevirt-cr.yaml" >/dev/null
k apply --server-side --force-conflicts -f "https://github.com/kubevirt/containerized-data-importer/releases/download/$CDI_VERSION/cdi-operator.yaml" >/dev/null
k wait crd cdis.cdi.kubevirt.io --for=condition=Established --timeout=120s >/dev/null
k apply --server-side --force-conflicts -f "https://github.com/kubevirt/containerized-data-importer/releases/download/$CDI_VERSION/cdi-cr.yaml" >/dev/null
check "KubeVirt is available" until_true 900 k -n kubevirt wait kv kubevirt --for=condition=Available --timeout=5s
check "CDI is available" until_true 600 k wait cdi cdi --for=condition=Available --timeout=5s
# CDI knows the common storage drivers, not OpenEBS's ZFS: its profile
# says how a VM's disk is claimed there (a dataset, for one machine).
k patch storageprofile exp-zfs --type merge -p '{"spec":{"claimPropertySets":[{"accessModes":["ReadWriteOnce"],"volumeMode":"Filesystem"}]}}' >/dev/null
kvm=$(k get nodes -o jsonpath='{.items[0].status.allocatable.devices\.kubevirt\.io/kvm}')
check "the machine offers /dev/kvm to VMs (nested virtualization): ${kvm:-none}" test "${kvm:-0}" != 0

echo "# a VM on a ZFS volume"
k -n exp apply -f - >/dev/null <<'EOF'
apiVersion: kubevirt.io/v1
kind: VirtualMachine
metadata: { name: cirros }
spec:
  runStrategy: Always
  dataVolumeTemplates:
    - metadata: { name: cirros-disk }
      spec:
        storage:
          storageClassName: exp-zfs
          resources: { requests: { storage: 1Gi } }
        source:
          http: { url: "https://download.cirros-cloud.net/0.6.3/cirros-0.6.3-x86_64-disk.img" }
  template:
    spec:
      domain:
        devices:
          disks:
            - { name: disk, disk: { bus: virtio } }
            - { name: cloudinit, disk: { bus: virtio } }
        resources: { requests: { memory: 256Mi } }
      # Its settings as a cloud-init disk (NoCloud): without one, CirrOS asks
      # a metadata server 20 times, about 50 s each, before its login.
      volumes:
        - { name: disk, dataVolume: { name: cirros-disk } }
        - name: cloudinit
          cloudInitNoCloud: { userData: "#cloud-config\nhostname: cirros\n" }
EOF
check "its disk is imported" until_true 900 sh -c '[ "$(kubectl -n exp get dv cirros-disk -o jsonpath={.status.phase})" = Succeeded ]'
check "the disk is a ZFS dataset" sh -c 'kubectl -n exp get pvc cirros-disk -o jsonpath={.spec.storageClassName} | grep -qx exp-zfs && kubectl get zfsvolumes -A --no-headers | grep -q .'
check "the VM runs" until_true 600 sh -c '[ "$(kubectl -n exp get vmi cirros -o jsonpath={.status.phase})" = Running ]'
booted() { k -n exp logs "$(k -n exp get pod -l vm.kubevirt.io/name=cirros -o name | head -1)" -c guest-console-log 2>/dev/null | grep -qi "login as"; }
check "its guest boots to a login (serial console)" until_true 900 booted
check "with hardware virtualization, not emulation" sh -c '! kubectl -n kubevirt get kv kubevirt -o jsonpath={.spec.configuration.developerConfiguration.useEmulation} | grep -q true'

echo "# its screen"
virtctl -n exp vnc cirros --proxy-only --port 5901 >/dev/null 2>&1 &
proxy=$!
rfb() { timeout 5 bash -c 'exec 3<>/dev/tcp/127.0.0.1/5901; head -c 12 <&3' | grep -q '^RFB '; }
check "VNC answers through the API" until_true 60 rfb
kill $proxy 2>/dev/null
virtctl -n exp vnc screenshot cirros --file "$out/cirros.png" >/dev/null 2>&1 && echo "      screenshot: $out/cirros.png"

echo "# what runs"
k get nodes -o wide | sed 's/^/      /'
k -n exp get vmi,dv,pvc 2>/dev/null | sed 's/^/      /'
echo
[ $failed = 0 ] && echo "all checks passed on $VM" || echo "$failed check(s) failed on $VM"
exit $((failed > 0))
