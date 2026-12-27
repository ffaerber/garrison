# shellcheck shell=bash
# operator: why an app does not run, a new app from nothing, data back.
section_operator() {
talk_setup || return 0
echo "# the operator finds out why an app does not run"
# First the operator learns to look by itself when an app keeps failing.
printf -- '- agent: operator\n  name: on-failure\n  on_alert: { alertname: ServiceFailing }\n  owner: alice\n  task: An app of todo keeps failing. Find out why from its stack'"'"'s tasks and logs, and say what to change, naming the setting.\n' >> "$tmp/routines.yaml"
opr=$(propose_config operator "The operator looks when an app keeps failing" "routines.yaml=$tmp/routines.yaml")
check "carol approves the operator's alert routine" test "$(review config carol "$opr")" = 201
check "the approval check passes"          until_true 90 approval_is "$opr" success
check "alice merges it"                    test "$(merge config alice "$opr")" = 200
# Its source, todo/quotes, was pushed by the deploy step: todo has several
# people now, so nobody pushes to main of its repos any more.
check "alice adds its stack, carol approves" set_stack todo quotes test/e2e/apps/stacks/quotes.yaml carol
quotes_deployed() { garrison applied | grep -q "^app todo/quotes@main quotes.todo "; }
check "its pipeline builds it and the deployer deploys it" until_true 900 quotes_deployed
quotes_crashes() { app_crashes quotes.todo web; }
check "it does not start"                  until_true 120 quotes_crashes
am_alerts() { kubectl --namespace garrison exec -i deployment/alertmanager -- wget -qO- http://localhost:9093/api/v2/alerts; }
quotes_alert() { am_alerts | python3 -c '
import json,sys
sys.exit(0 if any(a["labels"].get("alertname") == "ServiceFailing" and a["labels"].get("app") == "quotes" and a["labels"].get("unit") == "todo" for a in json.load(sys.stdin)) else 1)'; }
check "an alert fires: it keeps failing"   until_true 400 quotes_alert
check "todo's people see it in the feed"   in_feed_soon carol ns=todo 120 "e['kind'] == 'alert' and e['status'] == 'failed' and 'quotes.todo_web' in e['title']"
# Who outside todo sees it is home's TestEachSeesWhatTheyMayRead: here bob
# and carol are both todo's (the fixture team).
# alert_post: what the operator's run told: its report, a post in todo's
# feed, or a question to alice (ask_person), which it may ask first, e.g.
# whether to propose the fix; prints it.
alert_post() {
  feed alice "/api/events?limit=500&ns=todo" | python3 -c '
import json,sys
for e in json.load(sys.stdin):
    d = e.get("detail") or ""
    if e.get("agent") == "todo/operator" and ((e.get("kind") == "post" and "Routine on-failure, for alice (the alert ServiceFailing fired" in d) or e.get("kind") == "question"):
        print(d); sys.exit(0)
sys.exit(1)'
}
check "it starts the operator, which tells todo's people" until_true 600 alert_post
check "naming the missing setting"         grep -q QUOTES_FILE <<<"$(alert_post)"
check "the feed has its run"               in_feed carol ns=todo "e['kind'] == 'routine' and e['agent'] == 'todo/operator' and 'ServiceFailing' in e['title']"
at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask_agent todo alice "The quotes app of the unit todo, https://quotes.todo.$DOMAIN/, does not work. Find out why and tell me what to change.")
check "it looks at the stack, as alice"    grep -qE "mcp: alice: (stack_status|service_logs)" <<<"$(mcp_calls "$at" alice)"
# Asked once more in plainer words, as the other agent checks are
# (AGENTS.md): it looked at the stack, but its answer did not name it.
grep -q QUOTES_FILE <<<"$answer" ||
  answer=$(ask_agent todo alice "Which environment variable is missing in the stack of the quotes app of todo? Name it exactly.")
check "it names the missing setting"       grep -q QUOTES_FILE <<<"$answer"
check "alice removes its stack, carol approves" set_stack todo quotes - carol
quotes_gone() { app_gone quotes.todo; }
check "that takes the app down"            until_true 120 quotes_gone
check "and the alert resolves"             in_feed_soon carol ns=todo 300 "e['kind'] == 'alert' and e['status'] == 'ok' and 'quotes.todo_web' in e['title']"
git_api "" -o /dev/null -X DELETE "$hp/quotes"

echo "# alice has the operator set up a new app, from nothing"
answer=$(ask_agent garrison alice "We would like a space for our photo things, called photos, and in it a small web page called gallery that shows who is visiting. It is a ready-made program, traefik/whoami:v1.11 (it listens on port 80), so there is no code of ours. Only for us, behind our sign-in. Go ahead, no need to ask me anything.")
org_made() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$api/units/photos")" = 200 ]; }
# stack_pr: the pull request of photos/config by alice that adds
# stacks/gallery.yaml, open, or merged already: photos is new, so its human
# in the loop is off and the operator may merge it itself.
stack_pr() {
  local n
  for n in $(git_api "" "$api/repos/photos/config/changes?state=all&limit=10" | python3 -c 'import json,sys; [print(p["number"]) for p in json.load(sys.stdin) if p["author"]=="alice" and (p["state"]=="open" or p.get("merged"))]' 2>/dev/null); do
    git_api "" "$api/repos/photos/config/changes/$n/files" | grep -q '"path":"stacks/gallery.yaml"' && { echo "$n"; return 0; }
  done
  return 1
}
if ! org_made || ! stack_pr >/dev/null; then
  printf 'retry the operator did not do both; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent garrison alice "Please go ahead now: create_unit photos if it is missing, then propose stacks/gallery.yaml in photos/config with propose_change (image traefik/whoami:v1.11, port 80, entrypoint web, environment main private).")
fi
check "it makes the unit photos, as alice" org_made
photos_admin() { git_api "" "$api/repos/photos/config/raw/members.yaml" | python3 -c 'import sys,yaml; sys.exit(0 if (yaml.safe_load(sys.stdin) or {}).get("admins") == ["alice"] else 1)'; }
check "with alice as its first admin"      until_true 180 photos_admin
gpr=$(stack_pr)
check "it proposes stacks/gallery.yaml in photos' config, as alice" test -n "$gpr"
check "no repo for it, and nothing in garrison" bash -c '[ "$0" = 404 ] && [ "$1" = 404 ]' "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/photos/gallery")" "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/garrison/gallery")"
git_api "" "$api/repos/photos/config/raw/stacks/gallery.yaml?ref=$(git_api "" "$api/repos/photos/config/changes/${gpr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])' 2>/dev/null)" > "$tmp/gallery.yaml"
check "one the deployer takes"             garrison validate --in photos "$tmp/gallery.yaml"
gpr_merged() { git_api "" "$api/repos/photos/config/changes/${gpr:-0}" | grep -q '"state":"merged"'; }
if gpr_merged; then
  echo "info  the operator merged it itself: photos is new, its human in the loop off"
  merged_by_agents() { git_api "" "$api/repos/photos/config/changes/${gpr:-0}" | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["merged"]["by"] != "alice" else 1)'; }
  check "merged by the agents, not by alice" merged_by_agents
else
check "a root admin who did not write it approves" test "$(git_api "" -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"state":"approved","body":"Looks right."}' "$api/repos/photos/config/changes/${gpr:-0}/reviews")" = 201
photos_approved() {
  git_api "" "$api/repos/photos/config/checks/$(git_api "" "$api/repos/photos/config/changes/${gpr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])')" | python3 -c '
import json,sys
sys.exit(0 if any(s["context"] == "garrison/approval" and s["state"] == "success" for s in json.load(sys.stdin) or []) else 1)'
}
check "the approval check passes"          until_true 120 photos_approved
check "alice merges it"                    test "$(git_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{}' "$api/repos/photos/config/changes/${gpr:-0}/merge")" = 200
fi
gallery_deployed() { garrison applied | grep -q "^app photos/gallery@main gallery.photos "; }
check "the deployer deploys it"            until_true 300 gallery_deployed
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask_agent garrison bob "Make me a unit bobs for my own apps.")
check "bob cannot make a unit"        test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/units/bobs")" = 404
refused_ns() { refused_only "$since" bob create_unit "only root admins may"; }
check "the gateway refused every try"      refused_ns

echo "# alice has the operator bring todo's data back"
todo_ds=garrison/ns/todo/stacks/todo
was=$(zfs get -H -o value garrison:restored "$todo_ds")
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask_agent todo alice "I deleted todos in the todo app by mistake. Bring todo's data on main back to the newest snapshot taken before a deploy. Propose it; I know newer data gets lost. Do not ask back.")
# restore_pr: the open pull request of todo/config by alice that changes restores/.
restore_pr() {
  local n
  for n in $(git_api "" "$hp/config/changes?state=open&limit=10" | python3 -c 'import json,sys; [print(p["number"]) for p in json.load(sys.stdin) if p["author"]=="alice"]' 2>/dev/null); do
    git_api "" "$hp/config/changes/$n/files" | grep -q '"path":"restores/[^"]*\.yaml"' && { echo "$n"; return 0; }
  done
  return 1
}
if ! restore_pr >/dev/null; then
  printf 'retry the operator proposed no restore; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent todo alice "Please go ahead now: list_snapshots for the stack todo in todo, take the newest deploy-… one, and propose restores/todo.yaml in todo/config with propose_change (stack: todo, environment: main, snapshot: <its name>).")
fi
# Looked at again for a while, and what the log held is said: one look missed
# a call that was in it, and nothing told why.
lists_snaps() {
  local log
  log=$(logs_since "$since" gateway)
  grep -qE "mcp: alice: [a-z0-9./-]+: list_snapshots" <<<"$log" || { echo "the gateway's log since $since: $(tail -n 3 <<<"$log" | cut -c1-200)"; return 1; }
}
listed_soon() { until_true 30 lists_snaps || lists_snaps; }  # the last look says what it saw
check "it lists todo's snapshots, as alice" listed_soon
rpr=$(restore_pr)
check "it proposes a restore in todo's config, as alice" test -n "$rpr"
rhead=$(git_api "" "$hp/config/changes/${rpr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])' 2>/dev/null)
rfile=$(git_api "" "$hp/config/changes/${rpr:-0}/files" | python3 -c 'import json,sys; [print(f["path"]) for f in json.load(sys.stdin) if f["path"].startswith("restores/")]' 2>/dev/null | head -n1)
rsnap=$(git_api "" "$hp/config/raw/$rfile?ref=$rhead" | python3 -c 'import sys,yaml; print((yaml.safe_load(sys.stdin) or {}).get("snapshot",""))' 2>/dev/null)
check "of a snapshot todo has"             zfs list "$todo_ds@${rsnap:-none}"
check "carol approves it"                  test "$(git_api carol -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"state":"approved","body":"Go ahead."}' "$hp/config/changes/${rpr:-0}/reviews")" = 201
restore_approved() {
  git_api "" "$hp/config/checks/$rhead" | python3 -c '
import json,sys
sys.exit(0 if any(s["context"] == "garrison/approval" and s["state"] == "success" for s in json.load(sys.stdin) or []) else 1)'
}
check "the approval check passes"          until_true 120 restore_approved
check "alice merges it"                    test "$(git_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{}' "$hp/config/changes/${rpr:-0}/merge")" = 200
restored_again() { v=$(zfs get -H -o value garrison:restored "$todo_ds"); [ "$v" != - ] && [ "$v" != "$was" ]; }
check "the deployer restores it"           until_true 300 restored_again
todo_back() { status_is 302 todo.todo / 5; }
check "todo answers again"                 until_true 180 todo_back

}
