#!/usr/bin/env bash
# ready.sh SECONDS: waits until every pod of the platform runs, is ready, and
# has started since this machine booted, for up to SECONDS. Right after a
# boot, Kubernetes still shows the pods of before the shutdown as ready until
# the kubelet has looked again, so waiting for the Deployments alone returns
# at once.
#
# A pod whose container ended before the shutdown is sometimes never started
# again by the kubelet: sso sat "Completed" for ten minutes in clones of a
# fixture while every other pod restarted. A minute into the wait, such a pod
# is deleted, once, and its Deployment makes a new one.
set -uo pipefail
start=$SECONDS deadline=$((SECONDS + ${1:-300})) nudged=" "
not_ready() {
  kubectl --namespace garrison get pods --output json 2>/dev/null | python3 -c '
import json, sys, time
from datetime import datetime
boot = time.time() - float(open("/proc/uptime").read().split()[0])
bad = []
for p in json.load(sys.stdin)["items"]:
    if p["metadata"].get("deletionTimestamp") or p["status"].get("phase") not in ("Running", "Pending"):
        continue  # going, or a pod of before a reboot that a new one replaces
    cs = p["status"].get("containerStatuses") or []
    def fresh(c):
        run = (c.get("state") or {}).get("running")
        return c.get("ready") and run and datetime.fromisoformat(run["startedAt"].replace("Z", "+00:00")).timestamp() > boot
    if not cs or not all(fresh(c) for c in cs):
        bad.append(p["metadata"]["name"])
print(" ".join(bad))
' || echo "(the API does not answer)"
}
# stale: the pods whose containers all ended before this boot, with no init
# container still to finish (those wait for what they need, and their
# containers show the state of before the boot meanwhile).
stale() {
  kubectl --namespace garrison get pods --output json 2>/dev/null | python3 -c '
import json, sys, time
from datetime import datetime
boot = time.time() - float(open("/proc/uptime").read().split()[0])
def before(c):
    t = (c.get("state") or {}).get("terminated")
    return t and datetime.fromisoformat(t["finishedAt"].replace("Z", "+00:00")).timestamp() < boot
for p in json.load(sys.stdin)["items"]:
    cs = p["status"].get("containerStatuses") or []
    init = p["status"].get("initContainerStatuses") or []
    if any(not (c.get("state") or {}).get("terminated") for c in init):
        continue
    if not p["metadata"].get("deletionTimestamp") and cs and all(before(c) for c in cs):
        print(p["metadata"]["name"])
'
}
while :; do
  pending=$(not_ready)
  [ -z "$pending" ] && exit 0
  if [ $((SECONDS - start)) -ge 60 ]; then
    for p in $(stale); do
      [[ $nudged == *" $p "* ]] && continue
      echo "$p did not start again since the boot: deleting it, for its Deployment to make a new one" >&2
      kubectl --namespace garrison delete pod "$p" --wait=false >/dev/null 2>&1 || true
      nudged="$nudged$p "
    done
  fi
  if [ $SECONDS -ge $deadline ]; then
    echo "not ready: $pending" >&2
    exit 1
  fi
  sleep 3
done
