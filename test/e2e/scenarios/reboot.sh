# shellcheck shell=bash
# reboot: the machine lost its power (test/vm/steps.sh resets it, with no
# shutdown) and everything comes back with nobody touching it: the
# platform's pods, the pages, the runners, a pipeline's build, the app and
# its database, and no alert for the boot itself. steps.sh does not settle
# the VM after the reset, as it does after a snapshot: a machine at home
# gets no such help.
section_reboot() {
echo "# after a power loss"
check "the machine was reset just now"     test "$(cut -d. -f1 /proc/uptime)" -lt 600
# Each wait ends 15 minutes after the boot: together they say everything
# is back by then.
left() { local l=$(( 900 - $(cut -d. -f1 /proc/uptime) )); [ $l -gt 30 ] || l=30; echo $l; }
check "every pod of the platform runs again" test/e2e/ready.sh "$(left)"
# A pod of before the reset that never runs again shows Unknown (its
# containers were never stopped): it must run again or be replaced.
stuck() { kubectl get pods --all-namespaces --no-headers 2>/dev/null | awk '$4 ~ /Unknown/ { print $1 "/" $2 }'; }
none_stuck() { [ -z "$(stuck)" ]; }
until_true "$(left)" none_stuck
check "no pod is left Unknown"             none_stuck
stuck | sed 's/^/      /'
check "git answers"                      status_is 200 git / "$(left)"
# The app is behind the sign-in: it sends a stranger there.
check "app answers"                      status_is 302 app / "$(left)"
check "keycloak answers"                   status_is 200 keycloak /realms/garrison "$(left)"
dashboard() { [ "$(web -o /dev/null -w '%{http_code}' "https://$DOMAIN/")" = 302 ]; }
check "the dashboard answers"              until_true "$(left)" dashboard
runners_up() {
  local r
  for r in runner user-runner; do
    [ "$(kubectl --namespace garrison get deployment "$r" -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 1 ] || return 1
  done
}
check "both runners run"                   until_true "$(left)" runners_up

echo "# the app and its database"
check "todo is up again"                   status_is 302 todo.todo / "$(left)"
todo_open() {
  sso_login "$tmp/todo.jar" "https://todo.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/todo.html" alice >/dev/null 2>&1
  [ "$(web -b "$tmp/todo.jar" -o /dev/null -w '%{http_code}' "https://todo.todo.$DOMAIN/healthz")" = 200 ]
}
check "alice opens todo"                   until_true 120 todo_open
check "its database answers"               until_true 120 in_app todo.todo db pg_isready -q

echo "# a build after the reset"
# A change on a branch of todo/app: its pipeline runs on the user runner
# and builds with BuildKit, which runs in Docker beside the cluster.
local repo=$api/repos/todo/app branch=after-reset sha
hp=$api/repos/todo
sso_login "$tmp/git-alice.jar" "https://git.$DOMAIN/user/oauth2/keycloak" "$TEST_PASSWORD" "$tmp/git-alice.html" alice >/dev/null 2>&1
make_branch alice "$repo" "$branch" >/dev/null
date > "$tmp/reset.txt"
pushed() { case $(set_file app "$branch" RESET.txt "$tmp/reset.txt" "After a reset") in 200|201) ;; *) return 1 ;; esac; }
check "alice pushes a change to a branch" pushed
tip() { gitea_api "" "$repo/branches/$1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["commit"]["id"])' 2>/dev/null; }
sha=$(tip "$branch")
check "the branch has a commit of its own"  test -n "$sha" -a "$sha" != "$(tip main)"
# build: success, failure or running, of every job of that commit.
build() {
  gitea_api "" "$repo/actions/tasks?limit=20" | python3 -c '
import json,sys
runs=[r for r in json.load(sys.stdin).get("workflow_runs",[]) if r["head_sha"]==sys.argv[1]]
st={r["status"] for r in runs}
print("failure" if "failure" in st else "success" if runs and st=={"success"} else "running")' "$sha"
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
}
