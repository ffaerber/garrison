#!/usr/bin/env bash
# ready.sh SECONDS: waits until every pod of the platform runs, is ready, and
# has started since this machine booted, for up to SECONDS. Right after a
# boot, Kubernetes still shows the pods of before the shutdown as ready until
# the kubelet has looked again, so waiting for the Deployments alone returns
# at once.
#
# A minute into the wait, a pod still left from before the boot is deleted,
# once, and its Deployment makes a new one:
#   - one on the host's network (Traefik) whose address is not its machine's
#     any more: a test VM cloned from another boots with a new address, and
#     Traefik's Service kept sending to the old one, which another clone may
#     hold; Keycloak's address answered 502 for ten minutes, so sso, gateway
#     and agents waited for it until the clone was given up;
#   - one whose containers all ended before the boot, with no init container
#     still running.
set -uo pipefail
start=$SECONDS deadline=$((SECONDS + ${1:-300})) nudged=" "

# pods: a line per pod that is not ready, "NAME" or "NAME REASON" when it is
# left from before the boot (REASON says how).
pods() {
  local nodes
  nodes=$(kubectl get nodes --output json 2>/dev/null) || { echo "(the API does not answer)"; return; }
  kubectl --namespace garrison get pods --output json 2>/dev/null | NODES=$nodes python3 -c '
import json, os, sys, time
from datetime import datetime
# A test VM taken back to a snapshot with its memory has its clock set on, and
# would seem to have booted just now: when it did is in the file (vm_freeze),
# which a real boot empties /run of.
try:
    boot = float(open("/run/garrison-booted").read())
except OSError:
    boot = time.time() - float(open("/proc/uptime").read().split()[0])
def at(t):
    return datetime.fromisoformat(t.replace("Z", "+00:00")).timestamp()
ips = {n["metadata"]["name"]: {a["address"] for a in n["status"].get("addresses", []) if a["type"] == "InternalIP"}
       for n in json.loads(os.environ["NODES"])["items"]}
for p in json.load(sys.stdin)["items"]:
    if p["metadata"].get("deletionTimestamp") or p["status"].get("phase") not in ("Running", "Pending"):
        continue  # going, or a pod of before a reboot that a new one replaces
    name, spec, st = p["metadata"]["name"], p["spec"], p["status"]
    cs = st.get("containerStatuses") or []
    init = st.get("initContainerStatuses") or []
    def fresh(c):
        run = (c.get("state") or {}).get("running")
        return c.get("ready") and run and at(run["startedAt"]) > boot
    def before(c):
        t = (c.get("state") or {}).get("terminated")
        return t and at(t["finishedAt"]) < boot
    node_ips = ips.get(spec.get("nodeName"), set())
    if spec.get("hostNetwork") and node_ips and st.get("podIP") and st["podIP"] not in node_ips:
        print(name, "is on the old address " + st["podIP"] + ", its machine is on " + " ".join(sorted(node_ips)))
    elif cs and all(before(c) for c in cs) and all((c.get("state") or {}).get("terminated") for c in init):
        print(name, "did not start again since the boot")
    elif not cs or not all(fresh(c) for c in cs):
        print(name)
' || echo "(the API does not answer)"
}

while :; do
  list=$(pods)
  [ -z "$list" ] && exit 0
  if [ $((SECONDS - start)) -ge 60 ]; then
    while read -r p why; do
      [ -n "$why" ] && [ "${p#(}" = "$p" ] || continue
      [[ $nudged == *" $p "* ]] && continue
      echo "$p $why: deleting it, for its Deployment to make a new one" >&2
      kubectl --namespace garrison delete pod "$p" --wait=false >/dev/null 2>&1 || true
      nudged="$nudged$p "
    done <<<"$list"
  fi
  if [ $SECONDS -ge $deadline ]; then
    echo "not ready: $(cut -d' ' -f1 <<<"$list" | tr '\n' ' ')" >&2
    exit 1
  fi
  sleep 3
done
