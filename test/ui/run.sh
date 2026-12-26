#!/usr/bin/env bash
# test/ui/run.sh [NAME]: a browser scenario, test/ui/NAME.py (ui by default), in Playwright's Chromium,
# with UI_PART and UI_SITE passed on to it when set (a scenario in parts),
# and SEE_WHO, SEE_PAGE and SEE_TEXT (see.py, a look of an API scenario),
# in a pod on the test machine, which reaches every name of the installation
# at the machine's own address. The pod has a network of its own: on the
# machine's, Chromium saw every sandbox's pod come and go as a change of the
# network and dropped what it was loading (ERR_NETWORK_CHANGED), so the app
# said Garrison could not be reached. Its image, garrison-ui:test, is in every
# test VM (vm_images in test/vm/vm.sh); the scripts and the screenshots are on
# the machine's disk, where the box has them (test/vm/box.yaml).
# Runs in the box. Prints ok/FAIL lines; screenshots of each step, and of
# every failure, go to $OUT (/var/tmp/garrison-ui).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
# shellcheck disable=SC1091
. /etc/garrison/install.env
out=${OUT:-/var/tmp/garrison-ui}
# A look of `see` keeps the scenario's shots, and adds its own.
[ -n "${KEEP_OUT:-}" ] || rm -rf "$out"
mkdir -p "$out"
chmod 777 "$out"
# on_disk DIR: DIR of the box, as the machine has it.
on_disk() { sed 's#^/home/ubuntu#/var/lib/garrison-tests/home#; s#^/var/tmp#/var/lib/garrison-tests/tmp#' <<<"$1"; }
k() { kubectl --namespace garrison-tests "$@"; }
pod=ui-$(date +%s)-$RANDOM
# test/apps: what the people of the scenarios ask the agents to make.
export UI_PART=${UI_PART:-} UI_SITE=${UI_SITE:-} SEE_WHO=${SEE_WHO:-} SEE_PAGE=${SEE_PAGE:-} SEE_TEXT=${SEE_TEXT:-}
POD=$pod SCRIPT=${1:-ui}.py UI_DIR=$(on_disk "$PWD") APPS_DIR=$(on_disk "$(cd ../apps && pwd)") OUT_DIR=$(on_disk "$out") \
  GARRISON_IP=$(hostname -I | cut -d' ' -f1) DOMAIN=$DOMAIN TIMEZONE=${TIMEZONE:-UTC} ADMIN_USER=$ADMIN_USER \
  ADMIN_PASSWORD=$(cat /etc/garrison/admin-password) PASSWORD=${TEST_PASSWORD:-12345678} \
  python3 pod.py | k create --filename - >/dev/null
trap 'k delete pod "$pod" --ignore-not-found --wait=false >/dev/null 2>&1; rm -f "/var/tmp/$pod.log"' EXIT
phase() { k get pod "$pod" --output 'jsonpath={.status.phase}' 2>/dev/null; }
for _ in $(seq 120); do
  case $(phase) in Running|Succeeded|Failed) break ;; esac
  sleep 1
done
case $(phase) in
  Running|Succeeded|Failed) ;;
  *)
    echo "FAIL the browser's pod did not start within two minutes"
    k get events --field-selector "involvedObject.name=$pod" --output 'jsonpath={range .items[*]}{.reason}: {.message}{"\n"}{end}' | tail -5
    exit 1 ;;
esac
# Its log, until it ends; one that is cut short before is followed on.
seen=0
while :; do
  k logs --follow "$pod" 2>/dev/null | tail -n +$((seen + 1)) | tee "/var/tmp/$pod.log" || true
  seen=$((seen + $(wc -l < "/var/tmp/$pod.log")))
  case $(phase) in Running|Pending) sleep 1 ;; *) break ;; esac
done
[ "$(phase)" = Succeeded ]
