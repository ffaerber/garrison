# shellcheck shell=bash
# reboot: the machine lost its power (test/vm/steps.sh resets it, with no
# shutdown) and everything comes back with nobody touching it: the
# platform's pods, the pages, the runners, a pipeline's build, the app and
# its database, and no alert for the boot itself. steps.sh does not settle
# the VM after the reset, as it does after a snapshot: a machine at home
# gets no such help. Last, the machine is made short of memory, and Talos kills
# a sandbox before an app, and nothing of the platform.
section_reboot() {
echo "# after a power loss"
check "the machine was reset just now"     test "$(cut -d. -f1 /proc/uptime)" -lt 600
# Each wait ends 15 minutes after the boot: together they say everything
# is back by then.
left() { local l=$(( 900 - $(cut -d. -f1 /proc/uptime) )); [ $l -gt 30 ] || l=30; echo $l; }
check "every pod of the platform runs again" test/e2e/ready.sh "$(left)"
# A pod of before the reset that never runs again shows Unknown (its
# containers were never stopped): it must run again or be replaced. One that
# was replaced stays listed as ContainerStatusUnknown, ended: not stuck.
stuck() { kubectl get pods --all-namespaces --no-headers 2>/dev/null | awk '$4 == "Unknown" { print $1 "/" $2 }'; }
none_stuck() { [ -z "$(stuck)" ]; }
until_true "$(left)" none_stuck
check "no pod is left Unknown"             none_stuck
stuck | sed 's/^/      /'
check "git answers"                      status_is 200 git.garrison /v1/health "$(left)"
# The app is behind the sign-in: it sends a stranger there.
check "app answers"                      status_is 302 app.garrison / "$(left)"
check "keycloak answers"                   status_is 200 keycloak.garrison /realms/garrison "$(left)"
dashboard() { [ "$(web -o /dev/null -w '%{http_code}' "https://garrison.$DOMAIN/")" = 302 ]; }
check "the dashboard answers"              until_true "$(left)" dashboard
runners_up() {
  local r
  for r in runner user-runner; do
    [ "$(kubectl --namespace garrison get deployment "$r" -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 1 ] || return 1
  done
}
check "both runners run"                   until_true "$(left)" runners_up

echo "# the app and its database"
check "todo is up again"                   status_is 302 web.todo / "$(left)"
todo_open() {
  sso_login "$tmp/todo.jar" "https://web.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/todo.html" alice >/dev/null 2>&1
  [ "$(web -b "$tmp/todo.jar" -o /dev/null -w '%{http_code}' "https://web.todo.$DOMAIN/healthz")" = 200 ]
}
check "alice opens todo"                   until_true 120 todo_open
check "its database answers"               until_true 120 in_app web.todo db pg_isready -q

echo "# a build after the reset"
# A change on a branch of todo/web: its pipeline runs on the user runner
# and builds with BuildKit, which runs in Docker beside the cluster.
local repo=$api/repos/todo/web branch=after-reset sha
hp=$api/repos/todo
make_branch alice "$repo" "$branch" >/dev/null
date > "$tmp/reset.txt"
pushed() { [ "$(set_file web "$branch" RESET.txt "$tmp/reset.txt" "After a reset")" = 201 ]; }
check "alice pushes a change to a branch" pushed
tip() { branch_sha "$repo" "$1"; }
sha=$(tip "$branch")
check "the branch has a commit of its own"  test -n "$sha" -a "$sha" != "$(tip main)"
# build: success, failure or running, of every build of that commit.
build() {
  builds_of "$repo" "$sha" | python3 -c '
import json,sys
st={b["state"] for b in json.load(sys.stdin)}
print("failure" if st & {"failure","error"} else "success" if st=={"success"} else "running")'
}
build_done() { [ "$(build)" != running ]; }
build_ok() { [ "$(build)" = success ]; }
t0=$SECONDS
until_true 900 build_done
check "its pipeline builds it"             build_ok
echo "      built in $((SECONDS - t0))s"

echo "# the boot raises no alert"
# The deployer leaves failures of the first minutes after a boot alone
# (health.Settle): nothing that failed while the machine came up is
# reported as a service failing or down.
quiet() {
  local r
  r=$(grafana_api "" "$g/api/datasources/proxy/uid/prometheus/api/v1/query?query=ALERTS%7Balertstate%3D%22firing%22%2Calertname%3D~%22ServiceFailing%7CServiceDown%22%7D")
  grep -q '"result":\[\]' <<<"$r" || { echo "$r" | cut -c1-400; return 1; }
}
check "no ServiceFailing or ServiceDown fires" quiet

echo "# short of memory: a sandbox goes first, then an app, never the platform"
# eater NAME LIMIT MIB [STEP]: a pod in garrison-tests with the memory LIMIT,
# in bytes, that fills MIB of memory, STEP (12) three times a second, and
# keeps it.
eater() {
  kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: $1, namespace: garrison-tests }
spec:
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  containers:
    - name: eater
      image: alpine:3.25
      command: [awk, 'BEGIN { while (1) { if (i < $3) for (j = 0; j < ${4:-12}; j++) s[i++] = sprintf("%1048576s", "x"); system("sleep 0.3") } }']
      resources: { requests: { memory: 64Mi }, limits: { memory: "$2" } }
YAML
}
# ended NAME: when that pod's container ended, killed (exit code 137).
ended() { kubectl --namespace garrison-tests get pod "$1" -o jsonpath='{.status.containerStatuses[0].state.terminated.exitCode} {.status.containerStatuses[0].state.terminated.finishedAt}' 2>/dev/null | sed -n 's/^137 //p'; }
was_killed() { [ -n "$(ended "$1")" ]; }
# lives: the platform's pods that nothing works without, with their restarts.
lives() {
  kubectl --namespace garrison get pods -o json | python3 -c '
import json,sys
for p in json.load(sys.stdin)["items"]:
    if p["status"]["phase"] == "Running" and p["spec"].get("priorityClassName") == "system-node-critical":
        print(p["metadata"]["name"], sum(c["restartCount"] for c in p["status"].get("containerStatuses", [])))' | sort
}
lives > "$tmp/lives.before"
full() { [ "$(kubectl --namespace garrison-tests get pod small-sandbox -o jsonpath='{.status.phase}' 2>/dev/null)" = Running ]; }
sandbox_first() { [ -n "$(ended small-sandbox)" ] && [[ "$(ended small-sandbox)" < "$(ended big-app)" ]]; }
# The order is Talos's. When memory fills faster than Talos looks, the kernel
# kills the largest by itself, here the app, and the sandbox lives on: then
# once more, slower, up to three times. An order that is wrong stays wrong.
for step in 12 6 3; do
  # The sandbox's limit is marked as the agent service marks them (sandbox/kube.go).
  eater small-sandbox $((1024 * 1024 * 1024 - 4096)) 200
  until_true 120 full
  sleep 10
  eater big-app $((64 * 1024 * 1024 * 1024)) 100000 "$step"
  until_true 600 was_killed big-app || break
  if sandbox_first || [ "$step" = 3 ]; then break; fi
  echo "      the app went first, at $step MiB three times a second: again, slower"
  kubectl --namespace garrison-tests delete pod small-sandbox big-app --wait=true --timeout=120s >/dev/null
  sleep 20
done
check "the app is killed in the end"       was_killed big-app
check "the sandbox was, before it, small as it is" sandbox_first
lives > "$tmp/lives.after"
check "nothing of the platform was"        diff "$tmp/lives.before" "$tmp/lives.after"
check "ten of its pods were watched"       test "$(wc -l < "$tmp/lives.before")" -ge 10
kubectl --namespace garrison-tests delete pod small-sandbox big-app --wait=false >/dev/null

echo "# short of memory at once: the kernel kills before Talos looks"
# spared STACK: the kernel is told to spare it, as Kubernetes does for what
# is critical.
spared() { [ "$(kubectl --namespace garrison exec "deployment/$1" -- sh -c 'read -r n < /proc/1/oom_score_adj; echo "$n"' 2>/dev/null)" = -997 ]; }
for s in keycloak postgres git; do check "the kernel spares $s" spared "$s"; done
eater greedy $((64 * 1024 * 1024 * 1024)) 100000 1000
check "who takes it all is killed"         until_true 300 was_killed greedy
sleep 10
lives > "$tmp/lives.after"
check "nothing of the platform was, again" diff "$tmp/lives.before" "$tmp/lives.after"
kubectl --namespace garrison-tests delete pod greedy --wait=false >/dev/null
}
