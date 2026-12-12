# shellcheck shell=bash
# vms: a VM is a service of a stack (vm: in place of image:), deployed by
# the deployer like a container: KubeVirt runs it, CDI copies the image it
# starts from into its boot disk, and its disks are the stack's datasets on
# ZFS (garrison/kubevirt; docs/spec.md, "Stack format"). No LLM.
section_vms() {
echo "# KubeVirt, a system stack"
check "KubeVirt is available"              until_true 900 kubectl --namespace kubevirt wait kubevirt kubevirt --for condition=Available --timeout 5s
check "CDI is available"                   until_true 600 kubectl wait cdi cdi --for condition=Available --timeout 5s
# kvm: KubeVirt offers /dev/kvm as a device it counts in thousands ("1k").
kvm() { n=$(kubectl get nodes -o jsonpath='{.items[0].status.allocatable.devices\.kubevirt\.io/kvm}'); [ -n "$n" ] && [ "$n" != 0 ]; }
check "the machine offers /dev/kvm to VMs" until_true 300 kvm

echo "# a VM in todo's config"
cat > "$tmp/desk.yaml" <<'YAML'
entrypoint: desk
services:
  desk:
    vm:
      from: https://download.cirros-cloud.net/0.6.3/cirros-0.6.3-x86_64-disk.img
      disk: root
    resources: { memory: 256Mi }
    port: 80
    volumes:
      root: { dataset: root, size: 1Gi }
      data: { dataset: data, size: 1Gi }
environments:
  main: {}
YAML
check "alice proposes it, approved and merged" set_stack todo desk "$tmp/desk.yaml"
check "the deployer deploys it"            until_true 300 applied_app todo/desk@main
ns=$(app_ns desk.todo)
imported() { [ "$(kubectl --namespace "$ns" get datavolume data-root -o jsonpath='{.status.phase}')" = Succeeded ]; }
check "its image is copied into its boot disk" until_true 600 imported
# on_disk: the image is on the stack's own dataset, not on one CDI made for
# itself (CirrOS is about 20 MB; an empty dataset holds 96K).
on_disk() { [ "$(zfs get -Hp -o value referenced garrison/ns/todo/stacks/desk/desk.todo.root)" -gt 10000000 ]; }
check "on the stack's own dataset"          on_disk
on_zfs() {
  local d
  for d in root data; do
    [ "$(kubectl --namespace "$ns" get pvc "data-$d" -o jsonpath='{.status.phase} {.spec.volumeName}')" = "Bound desk.todo.$d" ] || return 1
    zfs list -H -o name "garrison/ns/todo/stacks/desk/desk.todo.$d" >/dev/null || return 1
  done
}
check "its disks are datasets of the stack" on_zfs
running() { [ "$(kubectl --namespace "$ns" get vmi desk -o jsonpath='{.status.phase}')" = Running ]; }
check "the VM runs"                        until_true 600 running
console() { kubectl --namespace "$ns" logs --selector vm.kubevirt.io/name=desk --container guest-console-log --tail -1 2>/dev/null; }
booted() { console | grep -q "login as"; }
check "it boots to a login (serial console)" until_true 600 booted
check "and sees its second disk"           bash -c 'grep -q "virtio_blk virtio[0-9]*: \[vdb\]" <<<"$0"' "$(console)"
hw() { ! kubectl --namespace "$ns" get vmi desk -o yaml | grep -q "useEmulation: true"; }
check "with hardware virtualization"       hw

echo "# its screen in the app"
listed() {
  api_as alice /v1/apps | python3 -c '
import json, sys
a = [a for a in json.load(sys.stdin) if a["unit"] == "todo" and a["app"] == "desk"]
sys.exit(0 if a and a[0].get("screen") and any(v["name"] == "desk" and v["ready"] for v in a[0].get("vms", [])) else 1)'
}
check "the Apps page lists it, running, with its screen" until_true 120 listed
# The screen as the front end opens it: KubeVirt's VNC, through Traefik and
# the API, as alice; held past Traefik's minute of reading.
screen() { python3 test/e2e/vnc_check.py "api.$DOMAIN" /v1/apps/todo/desk.todo/vms/desk/screen "https://app.$DOMAIN" "$tmp/home-alice.jar" "$ETC/tls.crt" 75; }
check "alice opens its screen, and it holds past a minute" screen
other_site() { [ "$(api_as alice /v1/apps/todo/desk.todo/vms/desk/screen -o /dev/null -w '%{http_code}' -H 'Origin: https://evil.example' -H 'Upgrade: websocket' -H 'Connection: Upgrade')" = 403 ]; }
check "but not from another site's page"   other_site

echo "# and gone again"
check "alice removes it"                   set_stack todo desk -
vm_gone() { ! kubectl --namespace "$ns" get virtualmachine desk >/dev/null 2>&1; }
check "the VM is gone"                     until_true 300 vm_gone
check "its disks stay, as an app's data do" zfs list -H -o name garrison/ns/todo/stacks/desk/desk.todo.root
}
