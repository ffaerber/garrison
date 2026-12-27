#!/usr/bin/env bash
# test/vm/talos-update.sh [--go-on]: Garrison updates the Talos it runs on
# (docs/talos.md, "Updating Talos"), in the VM garrison-talos. It installs
# Garrison on OLD (test/vm/talos.sh) and then asks for other versions the way
# a merged change does, by machines/system.yaml in garrison/config:
#   1. the newest version offered, which is good: it stays, also after a
#      restart. alice asks for it in the app, in a browser (test/ui/machine.py);
#   2. one whose kernel finds nothing to start;
#   3. one in which Talos starts and gives up;
#   4. one that starts, but has no ZFS, so Garrison does not run on it.
# After each of 2 to 4 the machine must be back on NEW with nobody's help,
# its data the same. About an hour, half of it the install. --go-on takes the machine as it is.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
OLD=${OLD:-v1.14.9}
VM=garrison-talos WORK=$PWD/bin/talos DOMAIN=home.test
case ${1:-} in
  --go-on) ;;
  "") export TALOS_VERSION=$OLD
      test/vm/talos.sh --fresh || exit 1
      # The first root admin and the test people.
      test/vm/talos-scenarios.sh setup || exit 1 ;;
  *) echo "unknown argument: $1" >&2; exit 2 ;;
esac
export KUBECONFIG=$WORK/machine/kubeconfig TALOSCONFIG=$WORK/machine/talosconfig PATH=$WORK/machine/bin:$PATH
ca=$WORK/machine/ca/ca.crt
ic() { sudo -n incus "$@" </dev/null; }
k() { kubectl --request-timeout=10s "$@"; }
node=$(k get nodes --output 'jsonpath={.items[0].status.addresses[?(@.type=="InternalIP")].address}')
[ -n "$node" ] || { echo "no Talos machine answers" >&2; exit 1; }
failed=0
check() { local name=$1; shift; if "$@"; then echo "ok    $name"; else echo "FAIL  $name"; failed=$((failed + 1)); fi; }
until_true() { local end=$((SECONDS + $1)); shift; until "$@" >/dev/null 2>&1; do [ $SECONDS -lt $end ] || return 1; sleep 3; done; }
at() { local host=$1 path=$2; shift 2; curl -sS --max-time 10 --cacert "$ca" --resolve "$host:443:$node" "$@" "https://$host$path"; }
psql() { k --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "$1"; }
runs() { k get nodes --output 'jsonpath={.items[0].status.nodeInfo.osImage}' | grep -qF "Talos ($1)"; }
report() { k --namespace garrison exec deployment/deployer -- wget -qO- http://localhost:8090/machine; }
field() { report 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(eval(sys.argv[1]) or "")' "$1" 2>/dev/null; }
ended() { [ "$(field 'd["update"]["commit"]')" != "$before" ] && [[ $(field 'd["update"]["phase"]') =~ ^(done|failed)$ ]]; }
answers() { [ "$(at git.garrison.$DOMAIN /v1/health -o /dev/null -w '%{http_code}')" = 200 ]; }

# As a merged change does: the platform's account commits the file to main.
key=$(k --namespace garrison get secret admin-password --output 'jsonpath={.data.admin-password}' | base64 -d |
  python3 -c 'import hashlib,hmac,sys; print(hmac.new(sys.stdin.read().strip().encode(), b"garrison git v1", hashlib.sha256).hexdigest())')
ask() { # VERSION [SCHEMATIC]
  before=$(field 'd["update"]["commit"]')
  local body code
  body=$(python3 -c '
import base64,json,sys,time
text = "talos: %s\nat: %s\n" % (sys.argv[1], time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()))
if sys.argv[2]: text += "schematic: " + sys.argv[2] + "\n"
print(json.dumps({"branch": "main", "message": "Talos " + sys.argv[1], "files": [{"path": "machines/system.yaml", "content": base64.b64encode(text.encode()).decode()}]}))' "$1" "${2:-}")
  # The key on stdin, never on a command line.
  code=$(printf 'header = "Authorization: Bearer %s"\n' "$key" | at git.garrison.$DOMAIN /v1/repos/garrison/config/commits -K - -X POST \
    -H 'Content-Type: application/json' -d "$body" -o "$WORK/asked.json" -w '%{http_code}')
  [ "$code" = 201 ] || { echo "asking answered $code: $(head -c 300 "$WORK/asked.json")"; return 1; }
}
schematic() { # EXTENSIONS KERNEL-ARG...
  local exts=$1; shift
  { echo 'customization:'; echo '  extraKernelArgs:'; printf '    - "%s"\n' "$@"
    echo '  systemExtensions:'; echo '    officialExtensions:'; printf '      - siderolabs/%s\n' $exts
  } | curl -fsS -X POST --data-binary @- https://factory.talos.dev/schematics | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
}
all="zfs gvisor util-linux-tools"
dead=$(schematic "$all" panic=10 rdinit=/not-there) && gives_up=$(schematic "$all" panic=10 -talos.platform talos.platform=nowhere) &&
  nozfs=$(schematic "gvisor util-linux-tools" panic=10) || exit 1

# How long nobody could use it: asked once a second.
log=$WORK/away.log; : > "$log"
( while :; do if answers 2>/dev/null; then echo "$(date +%s) up"; else echo "$(date +%s) down"; fi >> "$log"; sleep 1; done ) &
watcher=$!
trap 'kill $watcher 2>/dev/null' EXIT
away() { awk -v s="$1" '$1 >= s && $2 == "down" { n++ } END { print n + 0 }' "$log"; }

mark=$RANDOM
psql "CREATE TABLE IF NOT EXISTS talos_update (v int); DELETE FROM talos_update; INSERT INTO talos_update VALUES ($mark)" >/dev/null
kept() { [ "$(psql 'SELECT v FROM talos_update')" = $mark ]; }
gone() { ! k get namespace garrison-machine >/dev/null 2>&1 && ! k get clusterrole garrison-machine >/dev/null 2>&1; }
told() { # STATUS
  [ "$(psql "SELECT status FROM events WHERE kind = 'machine' AND commit <> '' ORDER BY id DESC LIMIT 1")" = "$1" ]
}
after() { # VERSION STATUS
  check "the machine runs $1" until_true 300 runs "$1"
  check "the Git server answers" until_true 600 answers
  check "the data are the same" until_true 120 kept
  check "the feed tells how it went" until_true 120 told "$2"
  check "the updater's rights over the machine are gone" until_true 180 gone
}
restart() {
  local boot; boot=$(talosctl -n "$node" -e "$node" read /proc/sys/kernel/random/boot_id)
  ic restart --force $VM
  until_true 300 bash -c '[ "$(talosctl -n "$0" -e "$0" read /proc/sys/kernel/random/boot_id 2>/dev/null || echo "$1")" != "$1" ]' "$node" "$boot"
}

# in_browser [PART]: test/ui/machine.py here, against the VM.
in_browser() {
  docker build -q -t garrison-ui test/ui >/dev/null || return 1
  mkdir -p "$WORK/shots"
  # owner's is made by the scenario setup, for the tests alone.
  OWNER_PASSWORD=$(talosctl -n "$node" -e "$node" read /var/lib/garrison/etc/test-owner-password) \
  ADMIN_PASSWORD=$(k --namespace garrison get secret admin-password --output 'jsonpath={.data.admin-password}' | base64 -d) \
    docker run --rm --network host -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD/test/ui:/ui:ro" -v "$WORK/shots:/out" -w /ui -e PYTHONDONTWRITEBYTECODE=1 \
      -e OUT=/out -e DOMAIN=$DOMAIN -e GARRISON_IP="$node" -e ADMIN_USER=admin -e ADMIN_PASSWORD -e OWNER_PASSWORD -e MACHINE_TO="$NEW" -e UI_PART="${1:-}" \
      garrison-ui python3 -u machine.py
}
if runs "$OLD"; then
  echo "# 1. the update from $OLD, asked for in the app"
  newest() { NEW=$(field 'd["offers"][-1]["version"]'); [ -n "$NEW" ]; }
  offers() { [ -n "$(field 'd["offers"][-1]["version"]')" ]; }
  check "a newer version is offered" until_true 300 offers
  newest || exit 1
  before=$(field 'd["update"]["commit"]') t=$(date +%s)
  in_browser || failed=$((failed + 1))
  begun() { [ "$(field 'd["update"]["commit"]')" != "$before" ]; }
  until_true 300 begun || { echo "FAIL  the update was not asked for"; exit 1; }
  check "the update to $NEW ends" until_true 2400 ended
  check "it is done" test "$(field 'd["update"]["phase"]')" = done
  echo "      $(field 'd["update"].get("why")')"
  after "$NEW" ok
  echo "      the Git server was away for $(away "$t") s"
  until_true 600 answers && in_browser after || failed=$((failed + 1))
  restart
  check "a restart starts $NEW again" until_true 300 runs "$NEW"
  until_true 900 answers
else
  NEW=$(k get nodes --output 'jsonpath={.items[0].status.nodeInfo.osImage}' | tr -d '()' | cut -d' ' -f2)
fi

bad() { # WHAT SCHEMATIC WORDS
  echo "# $1"
  local t; t=$(date +%s)
  # Everything of the platform must run before one begins.
  until_true 900 bash -c '! kubectl --namespace garrison get deployments,daemonsets,statefulsets --no-headers 2>&1 | awk "{ split(\$2, a, \"/\") } \$2 ~ /\// && a[1] != a[2] { bad = 1 } END { exit !bad }"'
  check "it is asked for" ask "$NEW" "$2"
  check "the update ends" until_true 3600 ended
  check "it was not taken" test "$(field 'd["update"]["phase"]')" = failed
  local why; why=$(field 'd["update"]["why"]'); echo "      $why"
  check "it says why" grep -qE "$3" <<<"$why"
  after "$NEW" failed
  echo "      the Git server was away for $(away "$t") s"
}
bad "2. a version whose kernel finds nothing to start" "$dead" "did not start"
bad "3. a version in which Talos starts and gives up" "$gives_up" "did not start"
bad "4. a version without ZFS" "$nozfs" "no ZFS"
restart
check "a restart starts $NEW, not one of the bad ones" until_true 300 runs "$NEW"
check "and Garrison on it" until_true 900 answers
echo
[ $failed = 0 ] && echo "all checks passed" || echo "$failed check(s) failed"
[ $failed = 0 ]
