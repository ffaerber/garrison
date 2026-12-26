# shellcheck shell=bash
# incident: the loop from a broken app back to a working one. todo's
# operator has a routine for when an app keeps failing. A change that
# makes todo's app stop at its start lands on main (as a slip a person
# makes): the app keeps failing, the alert fires, the operator looks and
# has the coder propose the fix (ask_agent, with a grant that routines may
# use), as alice; carol approves and
# merges it, and the app runs again and the alert resolves. From the
# fixture team.
section_incident() {
talk_setup || return 0
echo "# the operator looks when an app keeps failing, and has the coder fix it (a grant routines may use)"
cat >> "$tmp/routines.yaml" <<'YAML'
- agent: operator
  name: on-failure
  on_alert: { alertname: ServiceFailing }
  owner: alice
  task: An app of todo keeps failing since a recent change. Find out why from its stack's tasks and logs, and from the last changes merged into its repo. Then ask the coder (ask_agent) to propose the fix to that repo, a change that undoes what broke it, and say which change it proposed.
YAML
# A routine runs with nobody watching: the coder proposes there only with
# a grant that says routines may use it (unattended).
cat >> "$tmp/grants.yaml" <<'YAML'
- {agent: coder, repo: app, level: propose, unattended: true}
YAML
local opr before main_go
opr=$(propose_config incident "The operator looks when an app keeps failing" "routines.yaml=$tmp/routines.yaml" "grants.yaml=$tmp/grants.yaml")
check "carol approves the routine"         test "$(review config carol "$opr")" = 201
check "the approval check passes"          until_true 90 approval_is "$opr" success
check "alice merges it"                    merges config alice "$opr" carol

am_alerts() { kubectl --namespace garrison exec -i deployment/alertmanager -- wget -qO- http://localhost:9093/api/v2/alerts; }
todo_alert() { am_alerts | python3 -c '
import json,sys
sys.exit(0 if any(a["labels"].get("alertname") == "ServiceFailing" and a["labels"].get("app") == "todo" and a["labels"].get("unit") == "todo" for a in json.load(sys.stdin)) else 1)'; }
# A clone's first minutes can fire the alert already, as its services
# restart; Alertmanager would not send that firing again for hours, so
# the routine, newer than it, would never hear of the slip.
calm() { ! todo_alert; }
check "no alert fires for todo's app before" until_true 1200 calm
echo "# a change that stops the app at its start lands on main"
main_go=$(git_api "" "$hp/app/raw/main.go?ref=main")
check "the app has its main.go"            grep -q '^func main() {' <<<"$main_go"
# Behind an if, as a person would write it: a bare panic at the start is
# code after it that never runs, which go vet, and so the build, refuses.
sed '0,/^func main() {/s//func main() {\n\tif limit := 0; limit == 0 {\n\t\tpanic("todo: QUOTA_LIMIT is not set")\n\t}/' <<<"$main_go" > "$tmp/main.go"
check "it panics at its start now"         grep -q 'panic("todo: QUOTA_LIMIT is not set")' "$tmp/main.go"
before=$(last_pr app)
check "alice's change lands, carol approved it" to_main app main.go "$tmp/main.go" "Check the quota limit at the start"
# head_built: main's head of todo/app is what the deployer applied.
head_built() { local sha; sha=$(branch_sha "$hp/app" main) && [ -n "$sha" ] && garrison applied | grep -q "^app todo/todo@main todo.todo ${sha:0:12}"; }
check "it is built and deployed"           until_true 1200 head_built
broken() { app_crashes todo.todo web; }
check "the app fails"                      until_true 900 broken
check "an alert fires: it keeps failing"   until_true 600 todo_alert
before=$(last_pr app)

echo "# the operator looks, and the coder proposes the fix"
# fix_pr: a change of todo/app since the alert whose main.go has no such
# panic: the fix (open, or merged if the agents merge by themselves).
fix_pr() {
  local m sha
  for m in $(changes_py app all 'print(" ".join(str(c["number"]) for c in cs if c["number"] > int(sys.argv[1])))' "$before"); do
    git_api "" "$hp/app/changes/$m/files" | grep -q '"path":"main.go"' || continue
    sha=$(head_sha app "$m")
    git_api "" "$hp/app/raw/main.go?ref=$sha" | grep -q 'QUOTA_LIMIT is not set' || { echo "$m"; return 0; }
  done
  return 1
}
check "the coder proposes the fix, by itself" until_true 1200 fix_pr
op_post() {
  feed alice "/api/events?limit=500&ns=todo" | python3 -c '
import json,sys
for e in json.load(sys.stdin):
    d = e.get("detail") or ""
    if e.get("agent") == "todo/operator" and ((e.get("kind") == "post" and "Routine on-failure" in d) or e.get("kind") == "question"):
        print(d); sys.exit(0)
sys.exit(1)'
}
check "the operator tells todo's people"   until_true 600 op_post
printf 'note  it said: %s\n' "$(op_post | head -c 400 | tr '\n' ' ')"
check "the coder was asked by the operator" bash -c '[ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT count(*) FROM agent_traces t JOIN agent_traces up ON up.id = t.parent WHERE t.agent = '"'"'todo/coder'"'"' AND up.agent = '"'"'todo/operator'"'"'" 2>/dev/null)" != 0 ]'
local fix
fix=$(fix_pr)
if [ "$(git_api "" "$hp/app/changes/${fix:-0}" | jval 'd["state"]')" = open ]; then
  check "carol approves the fix"           test "$(review app carol "${fix:-0}")" = 201
  check "and merges it"                    merges app carol "${fix:-0}" carol
fi

echo "# the app runs again"
# running_again: web is rolled out, and its pods ready and not restarting
# now (one that stopped once while its database restarted still counts).
web_restarts() { kubectl --namespace app-todo-todo get pods --selector garrison.io/service=web --field-selector status.phase!=Failed --output jsonpath='{range .items[*]}{.status.containerStatuses[0].ready}{" "}{.status.containerStatuses[0].restartCount}{"\n"}{end}'; }
running_again() {
  local a b
  kubectl --namespace app-todo-todo rollout status deployment/web --timeout 10s >/dev/null 2>&1 || return 1
  a=$(web_restarts); sleep 30; b=$(web_restarts)
  [ -n "$a" ] && [ "$a" = "$b" ] && ! grep -qv '^true ' <<<"$b"
}
check "the app runs again"                 until_true 1200 running_again
check "and the alert resolves"             in_feed_soon carol ns=todo 600 "e['kind'] == 'alert' and e['status'] == 'ok' and 'todo.todo_web' in e['title']"
}
