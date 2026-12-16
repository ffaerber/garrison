#!/usr/bin/env bash
# test/ui/run.sh [NAME]: a browser scenario, test/ui/NAME.py (ui by default), in Playwright's Chromium,
# with UI_PART and UI_SITE passed on to it when set (a scenario in parts),
# and SEE_WHO, SEE_PAGE and SEE_TEXT (see.py, a look of an API scenario),
# in a container on this machine, which reaches every name of the
# installation at the machine's own address. The container has a network
# of its own: on the host's, Chromium saw every sandbox's pod come and go as
# a change of the network and dropped what it was loading
# (ERR_NETWORK_CHANGED), so the app said Garrison could not be reached.
# Runs on the machine, as root. Prints ok/FAIL
# lines; screenshots of each step, and of every failure, go to $OUT
# (/var/tmp/garrison-ui).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
# shellcheck disable=SC1091
. /etc/garrison/install.env
out=${OUT:-/var/tmp/garrison-ui}
# A look of `see` keeps the scenario's shots, and adds its own.
[ -n "${KEEP_OUT:-}" ] || rm -rf "$out"
mkdir -p "$out"
# Pulling Playwright's image of over a gigabyte can drop halfway ("failed to
# send write: EOF"); a clone has none yet, so it is tried again.
for try in 1 2 3; do
  docker build -q -t garrison-ui . >/dev/null && break
  [ "$try" = 3 ] && exit 1
  echo "building the browser's image failed; trying again" >&2
  sleep 10
done
# test/apps: what the people of the scenarios ask the agents to make.
docker run --rm -e GARRISON_IP="$(hostname -I | cut -d' ' -f1)" -v "$PWD:/ui:ro" -v "$PWD/../apps:/apps:ro" -v "$out:/out" -w /ui \
  -e OUT=/out -e DOMAIN="$DOMAIN" -e TIMEZONE="${TIMEZONE:-UTC}" -e ADMIN_USER="$ADMIN_USER" \
  -e ADMIN_PASSWORD="$(cat /etc/garrison/admin-password)" -e PASSWORD="${TEST_PASSWORD:-12345678}" \
  -e UI_PART -e UI_SITE -e SEE_WHO -e SEE_PAGE -e SEE_TEXT \
  garrison-ui python3 -u "${1:-ui}.py"
