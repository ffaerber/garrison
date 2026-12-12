# shellcheck shell=bash
# vmwork: an agent works in a throwaway VM of its own (vm_start, vm_run,
# vm_stop; internal/vms): alice asks the operator, in her words, what a
# fresh Ubuntu has; it starts one, runs commands in it over SSH and throws
# it away. The VM is in garrison-vms, from a container disk, kept nowhere.
section_vmwork() {
echo "# alice asks the operator to try something on a fresh Ubuntu"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
cid=$(chat_start alice garrison/operator)
check "alice starts a chat with the operator" test -n "$cid"
ask="Could you try something for me on a fresh Ubuntu machine? I'd like to know which kernel version a newly installed Ubuntu runs, and whether curl is there out of the box. Throw the machine away afterwards, please."
answer=$(chat_say alice "${cid:-0}" "$ask")
used() { logs_since "$since" agents | grep -q "alice: garrison/operator: $1"; }
if ! used "vm_run vm-"; then
  printf 'retry the operator started no VM; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(chat_say alice "${cid:-0}" "Please use vm_start with image ubuntu, then vm_run with the command: uname -r; command -v curl; then vm_stop, and tell me what it said.")
fi
check "it started a VM"                    used "vm_start ubuntu"
check "and ran commands in it"             used "vm_run vm-"
check "it tells alice the kernel"          grep -qE '[0-9]+\.[0-9]+\.[0-9]+' <<<"$answer"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"
none_left() { [ -z "$(kubectl --namespace garrison-vms get virtualmachineinstances.kubevirt.io --output name 2>/dev/null)" ]; }
check "and threw the VM away"              until_true 120 none_left
}
