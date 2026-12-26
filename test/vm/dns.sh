#!/usr/bin/env bash
# Wildcard DNS for the test VM, so every hostname of the test installation
# opens in a browser on this computer without editing /etc/hosts.
#
#   test/vm/dns.sh        *.<domain> and <domain> resolve to the VM
#   test/vm/dns.sh --off  undo it on this computer
#
# A small DNS server in the VM answers for the domain, and systemd-resolved on
# this computer is told to ask it for that domain only. The setting lasts until
# the next reboot of either; run the script again then.
set -euo pipefail

VM=${VM:-garrison-test}
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck disable=SC1090
DOMAIN=$(. "$ROOT/${ANSWERS:-test/answers/selfsigned.env}" && echo "$DOMAIN")

# shellcheck source=test/vm/vm.sh
. "$ROOT/test/vm/vm.sh"
ip=$(vm_ip "$VM")
[ -n "$ip" ] || { echo "VM $VM has no address" >&2; exit 1; }
# The interface on this computer that reaches the VM.
link=$(ip -o route get "$ip" | sed -n 's/.* dev \([^ ]*\).*/\1/p')

if [ "${1:-}" = --off ]; then
  sudo resolvectl revert "$link"
  echo "DNS for $DOMAIN removed from $link"
  exit 0
fi

# dnsmasq in the VM's box (test/vm/box.yaml has it), which answers only for
# the test domain and only on the VM's own address. One from before is
# replaced; it ends with the box, so also when the VM restarts.
# shellcheck disable=SC2016
vm_exec "$VM" -- bash -c '
  pkill -x dnsmasq; sleep 1
  exec dnsmasq --conf-file=/dev/null --listen-address="$2" --bind-interfaces --no-resolv --no-hosts --address="/$1/$2" \
    --pid-file=/run/garrison-test-dns.pid' dns "$DOMAIN" "$ip" </dev/null

sudo resolvectl dns "$link" "$ip"
sudo resolvectl domain "$link" "~$DOMAIN"
echo "*.$DOMAIN now resolves to $ip (via $link)"
