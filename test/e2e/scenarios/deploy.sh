# shellcheck shell=bash
# deploy: a unit with an app of its own, built and deployed by its
# pipeline on the user runner. Leaves todo/web running.
section_deploy() {
echo "# deploying an app through its pipeline"
# alice and bob follow their live feeds throughout, as with the app open.
listen alice; listen bob
repo=$api/repos/todo/web
check "bob cannot create a unit" \
  test "$(git_api bob -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"admins":["bob"],"members":[]}' "$api/units/bobs-unit")" = 403
check "alice creates the unit todo"     test "$(make_unit todo "Our todo list")" = 200
check "alice signs in to the app"           until_true 120 home_login alice
# Only garrison/* repos have the branch upstream, for releases; an app's
# default stays main, the branch agents propose to.
default_main() { has_branch "$api/repos/todo/web" main; }
# A config repo is there once its files are: members.yaml, on main.
has_config() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/${1:-todo}/config/raw/members.yaml?ref=main")" = 200 ]; }
check "todo has its config"            until_true 120 has_config
starts_off() { git_api "" -f "$api/repos/todo/config/raw/autonomy.yaml" | grep -q '^decide: agents'; }
check "a new unit starts with the human in the loop off" starts_off

up() { [ "$(web -b "$tmp/$1.jar" -o /dev/null -w '%{http_code}' "https://$1.$DOMAIN/healthz")" = 200 ]; }
# app_login HOST: signs alice in to an app once Traefik routes its hostname,
# which happens a few seconds after the deployer deploys it.
app_login() {
  status_is 302 "$1" / 120 >/dev/null || return 1
  sso_login "$tmp/$1.jar" "https://$1.$DOMAIN/" "$TEST_PASSWORD" "$tmp/$1.html" alice >/dev/null 2>&1
  up "$1"
}
echo "# the agents make the todo app"
# Garrison has no example app: alice asks for one in words
# (test/apps/todo.md), and with the human in the loop off, the agents
# write, merge and deploy it by themselves. todo_ready says what is
# missing of what she asked for.
todo_ready() {
  local miss=0 page
  [ "$(git_api "" -o /dev/null -w '%{http_code}' "$repo")" = 200 ] || { echo "there is no repo todo/web"; return 1; }
  [ "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/todo/config/raw/stacks/web.yaml?ref=main")" = 200 ] ||
    { echo "todo/config has no stacks/web.yaml on main"; miss=1; }
  has_branch "$repo" dev || { echo "todo/web has no branch dev"; miss=1; }
  garrison applied | grep -q "^app todo/web@main " || { echo "main is not deployed as web (is its pipeline green?)"; return 1; }
  { status_is 302 web.todo / 5 >/dev/null && sso_login "$tmp/web.todo.jar" "https://web.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/web.todo.html" alice >/dev/null 2>&1 && up web.todo; } ||
    { echo "https://web.todo.$DOMAIN/healthz does not answer 200 for a signed-in person"; return 1; }
  page=$(web -b "$tmp/web.todo.jar" "https://web.todo.$DOMAIN/")
  grep -q '<h1>Todo</h1>' <<<"$page" || { echo "the page has no <h1>Todo</h1>"; miss=1; }
  grep -q -- '--bg: #f6f7f9;' <<<"$page" || { echo "the page has no --bg: #f6f7f9;"; miss=1; }
  grep -q 'action="/todos"' <<<"$page" || { echo "the page has no form posting to /todos"; miss=1; }
  [ "$(web -b "$tmp/web.todo.jar" "https://web.todo.$DOMAIN/api/todos" | head -c1)" = "[" ] ||
    { echo "GET /api/todos does not answer a JSON list"; miss=1; }
  return $miss
}
check "alice asks for a todo app; the agents make and deploy it" app_by_agents todo alice test/apps/todo.md todo_ready
check "its default branch is main"     default_main
check "with no branch upstream"        no_branch "$api/repos/todo/web" "upstream"
# The scenarios from here on are about people approving: todo has it on.
check "alice turns it on, on todo's page"  human_on todo
# The talk step's quotes app, which fails for a missing setting: pushed now,
# while alice is todo's only person. Once it has more, the members sync
# protects main of every repo, and a push right after making the repo would
# race it.
check "the quotes app's source goes to todo/quotes" installer/push-repo.sh --update todo/quotes test/e2e/apps/quotes
# head_of BRANCH: the branch's commit, waiting for it to be there.
head_of() {
  local i sha
  for i in $(seq 30); do
    sha=$(branch_sha "$repo" "$1")
    [ -n "$sha" ] && { echo "$sha"; return 0; }
    sleep 2
  done
  return 1
}
good=$(head_of main)
check "main's commit is known"            test -n "$good"
# pipeline SHA: success when every build of that commit succeeded, failure
# when one failed (.garrison/build.yaml, on the user runner).
pipeline() {
  builds_of "$repo" "$1" | python3 -c '
import json,sys
st={b["state"] for b in json.load(sys.stdin)}
print("failure" if st & {"failure","error"} else "success" if st=={"success"} else "running")'
}
pipeline_is() { [ "$(pipeline "$1")" = "$2" ]; }
pipeline_done() { [ "$(pipeline "$1")" != running ]; }
pipeline_logs() {
  local id
  for id in $(builds_of "$repo" "$1" | python3 -c 'import json,sys; [print(b["id"]) for b in json.load(sys.stdin)]'); do
    echo "--- build $id"; git_api "" "$api/builds/$id/log" | tail -n 25
  done
}
until_true 900 pipeline_done "$good"
[ "$(pipeline "$good")" = success ] || pipeline_logs "$good"
check "the pipeline tests, builds and pushes the image" pipeline_is "$good" success
check "the image is in todo's registry" test "$(image_of todo/web "${good:0:12}")" = 200
deployed() { garrison applied | grep -q "^app todo/web@$1 [a-z.-]* $2"; }
check "the deployer deploys main as web" until_true 300 deployed main "$good"
check "todo is behind the sign-in"         status_is 302 web.todo / 120
check "alice opens todo"                   until_true 120 app_login web.todo
# The agents link apps by the addresses list_stacks and unit.md give, read
# from the apps' Ingresses: the gateway must be allowed to list them.
todo_address() { feed alice /u/todo.md | grep -q "^- web.todo: https://todo.$DOMAIN/ https://web.todo.$DOMAIN/"; }
check "todo's unit.md gives its addresses, the short one first" until_true 60 todo_address
# The app named like its unit answers at the unit's own name too, with the
# sign-in alice has already.
short_todo() { [ "$(web -b "$tmp/web.todo.jar" -o /dev/null -w '%{http_code}' "https://todo.$DOMAIN/healthz")" = 200 ]; }
check "it answers at todo.<domain> too"    until_true 60 short_todo
check "behind the sign-in there as well"   status_is 302 todo / 10
check "dev has no short address"           test "$(web -o /dev/null -w '%{http_code}' "https://dev-todo.$DOMAIN/")" = 404
todo_api() { web -b "$tmp/$1.jar" -H "Origin: https://$1.$DOMAIN" -H 'Content-Type: application/json' "${@:2}"; }
check "alice adds a todo"                  grep -q '"created_by":"alice"' <<<"$(todo_api web.todo -X POST -d '{"title":"Water the plants"}' "https://web.todo.$DOMAIN/api/todos")"
# todo is for its people (private: unit), and bob has an account but is not
# one of them. An agent's browser gets in, as it works for them.
bob_gets() { sso_login "$tmp/todo-$1.jar" "https://$1.$DOMAIN/" "$TEST_PASSWORD" "$tmp/todo-$1.html" bob >/dev/null 2>&1; [ "$(web -b "$tmp/todo-$1.jar" -o "$tmp/todo-$1.html" -w '%{http_code}' "https://$1.$DOMAIN/")" = "$2" ]; }
check "bob, who is not in todo, does not get in" until_true 120 bob_gets web.todo 403
check "he is told whose page it is"        grep -q "people of todo" "$tmp/todo-web.todo.html"
check "nor at its short address"           bob_gets todo 403
todo_looks() {
  local key
  key=$(python3 -c 'import hmac,hashlib,sys; print(hmac.new(sys.argv[1].encode(), b"garrison agent service v1", hashlib.sha256).hexdigest())' "$PASSWORD")
  sys_curl -sS --max-time 90 -H "X-Garrison-Service: $key" -H "X-Garrison-Owner: alice" -H "X-Garrison-Started-By: routine todo/sentry/e2e" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d "$(python3 -c 'import json,sys; print(json.dumps({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"browse","arguments":{"url":sys.argv[1]}}}))' "https://web.todo.$DOMAIN/")" \
    "http://gateway:8080/mcp/$1/sentry" > "$tmp/todo-looks"
  grep -q 'Page: Todo' "$tmp/todo-looks"
}
check "todo's sentry sees it in its browser" until_true 120 todo_looks todo
# A unit opens its app to everyone with an account, for an admin to merge.
git_api "" "$api/repos/todo/config/raw/stacks/web.yaml?ref=main" > "$tmp/todo-unit.yaml"
sed 's/private: unit/private: true/' "$tmp/todo-unit.yaml" > "$tmp/todo-all.yaml"
check "the stack says that it is for the unit" grep -q 'private: unit' "$tmp/todo-unit.yaml"
check "alice opens it to everyone with an account" set_stack todo web "$tmp/todo-all.yaml"
# Bob signs in too: everyone has a list of their own.
bob_api() { web -b "$tmp/todo-bob.jar" -H "Origin: https://web.todo.$DOMAIN" -H 'Content-Type: application/json' "$@"; }
bob_login() {
  sso_login "$tmp/todo-bob.jar" "https://web.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/todo-bob.html" bob >/dev/null 2>&1
  [ "$(bob_api -o /dev/null -w '%{http_code}' "https://web.todo.$DOMAIN/api/todos")" = 200 ]
}
check "bob signs in to todo too"           until_true 300 bob_login
check "his list is empty: alice's todo is hers" test "$(bob_api "https://web.todo.$DOMAIN/api/todos")" = "[]"
check "he adds his own"                    grep -q '"created_by":"bob"' <<<"$(bob_api -X POST -d '{"title":"Fix the bike"}' "https://web.todo.$DOMAIN/api/todos")"
check "alice does not see it"              bash -c '! grep -q "Fix the bike" <<<"$0"' "$(todo_api web.todo "https://web.todo.$DOMAIN/api/todos")"
alice_todo=$(todo_api web.todo "https://web.todo.$DOMAIN/api/todos" | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])')
bob_api -o /dev/null -X POST "https://web.todo.$DOMAIN/todos/$alice_todo/delete"
check "he cannot delete hers"              grep -q 'Water the plants' <<<"$(todo_api web.todo "https://web.todo.$DOMAIN/api/todos")"
check "its database has its own dataset, its size capping its data" test "$(zfs get -H -o value refquota garrison/ns/todo/stacks/web/web.todo.todo-db)" = 2G
# Snapshots apart (docs/storage.md, "Space"): no quota, once the deployer
# has looked again; the zfs pod keeps them to the volume's size.
limited() { [ "$(zfs get -H -o value quota garrison/ns/todo/stacks/web/web.todo.todo-db)" = none ] &&
  [ "$(kubectl --namespace garrison get zfsvolumes.zfs.openebs.io web.todo.todo-db --output 'jsonpath={.metadata.labels.garrison\.io/limits}')" = refquota ]; }
check "and its snapshots do not count against it" until_true 120 limited
check "its password is a generated secret" app_secret web.todo db-password
todo_agents() { [ "$(api_send alice GET "/v1/chats/agents?unit=todo")" = 200 ] && grep -q '"id":"todo/coder"' "$tmp/api-alice.json"; }
check "alice may talk to todo's agents in the app" until_true 120 todo_agents

echo "# a dev environment"
# The agents made the branch dev, as alice asked.
check "todo/web has the branch dev"        has_branch "$repo" "dev"
check "the deployer deploys dev as dev-web" until_true 900 deployed dev "$(head_of dev)"
check "alice opens dev-web"               until_true 120 app_login dev-web.todo
dev_empty() { [ "$(todo_api dev-web.todo "https://dev-web.todo.$DOMAIN/api/todos")" = "[]" ]; }
check "dev has its own, empty database"    until_true 60 dev_empty

echo "# nobody breaks main by a push"
# alice works on her computer, with git and a token of hers.
mine=$tmp/laptop
(umask 077; mkdir -p "$mine"; printf 'machine git.garrison.%s login alice password %s\n' "$DOMAIN" \
  "$(git_api alice -X POST -H 'Content-Type: application/json' -d '{"name":"laptop"}' "$api/accounts/alice/tokens" | jval 'd["secret"]')" > "$mine/.netrc")
my_git() {
  HOME=$mine GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 git -c http.sslCAInfo="$ETC/trust.crt" \
    -c "http.curloptResolve=git.garrison.$DOMAIN:443:127.0.0.1" -c user.name=alice -c user.email=alice@home.test -C "$mine" "$@" 2>&1
}
check "alice clones todo/web with a token of hers" my_git clone -q "https://git.garrison.$DOMAIN/todo/web.git" web
printf 'package main\n\nimport "testing"\n\nfunc TestBreaks(t *testing.T) { t.Fatal("on purpose") }\n' > "$mine/web/breaks_test.go"
my_git -C web add . >/dev/null; my_git -C web commit -qm "Break it" >/dev/null
protected() { said=$(my_git -C web push origin HEAD:main) && return 1; grep -q "git push origin HEAD:refs/for/main" <<<"$said"; }
check "her push to main is refused, and says how to propose it" until_true 90 protected
said=$(my_git -C web push origin HEAD:refs/for/main)
mynr=$(sed -n 's/.*change #\([0-9]*\):.*/\1/p' <<<"$said" | head -n1)
check "so she proposes it, and is told its change" test -n "$mynr"
build_failed() { git_api "" "$repo/changes/${mynr:-0}" | python3 -c 'import json,sys; sys.exit(0 if any("its build failed" in w for w in json.load(sys.stdin)["status"].get("why") or []) else 1)'; }
check "its build fails"                    until_true 900 build_failed
check "so it is not merged"                change_is "$repo" "${mynr:-0}" open
check "and main is as it was"              test "$(head_of main)" = "$good"
rm "$mine/web/breaks_test.go"; printf '\nA note by alice.\n' >> "$mine/web/README.md"
my_git -C web add . >/dev/null; my_git -C web commit -qm "Repair it, and a note" >/dev/null
check "she pushes the repair to the same change" grep -q "change #$mynr:" <<<"$(my_git -C web push origin HEAD:refs/for/main)"
check "which is merged by itself once its build passed" until_true 900 change_is "$repo" "${mynr:-0}" merged
good=$(head_of main)
until_true 900 pipeline_done "$good"
check "and is deployed"                    until_true 300 deployed main "$good"

echo "# a failing test stops the deploy"
# Past the rule, as only the platform's account can push to main: what is
# built there and fails is not deployed either.
printf 'package main\n\nimport "testing"\n\nfunc TestFailsOnPurpose(t *testing.T) { t.Fatal("on purpose") }\n' > "$tmp/fail_test.go"
git_post "" "$repo/commits" "$(files_json main main "Add a failing test" "fail_test.go=$tmp/fail_test.go")" >/dev/null
bad=$(head_of main)
until_true 900 pipeline_done "$bad"
check "the pipeline fails"                 pipeline_is "$bad" failure
check "no image is built for it"           test "$(image_of todo/web "${bad:0:12}")" = 404
sleep 30
check "main keeps running the last good commit" deployed main "$good"
check "todo still answers"                 up web.todo
git_post "" "$repo/commits" "$(files_json main main "Remove the failing test" "fail_test.go=-")" >/dev/null
fixed=$(head_of main)
until_true 900 pipeline_done "$fixed"
[ "$(pipeline "$fixed")" = success ] || pipeline_logs "$fixed"
check "the fix passes the pipeline"        pipeline_is "$fixed" success
check "the deployer deploys it"          until_true 300 deployed main "$fixed"
check "the todo survived the redeploy"     until_true 120 bash -c "$(declare -f web todo_api); ETC=$ETC TRUST=$TRUST DOMAIN=$DOMAIN tmp=$tmp; todo_api web.todo https://web.todo.$DOMAIN/api/todos | grep -q 'Water the plants'"

echo "# snapshots and restore"
todo_ds=garrison/ns/todo/stacks/web
snap=$(zfs list -H -t snapshot -o name -s creation -d 1 "$todo_ds" | grep "@deploy-.*-${fixed:0:7}$" | tail -n1 | cut -d@ -f2)
check "the deployer snapshots todo before redeploying it" test -n "$snap"
check "with its database"                  zfs list "$todo_ds/web.todo.todo-db@$snap"
listed() { grep -q "\"$snap\"" /var/lib/garrison/deployer/snapshots.json; }
check "and lists it for the agents"        until_true 60 listed
check "Sanoid snapshots on a schedule"     systemctl is-active sanoid.timer
# As its timer does every 15 minutes.
systemctl start sanoid.service
autosnap() { zfs list -H -t snapshot -o name "$todo_ds/web.todo.todo-db" | grep -q '@autosnap_.*_hourly$'; }
check "the apps' data too"                 autosnap
# plants: the ids of the todo "Water the plants"; fails, saying what came, on
# an answer that is not the list.
plants() { todo_api web.todo "https://web.todo.$DOMAIN/api/todos" | python3 -c '
import json,sys
raw = sys.stdin.read()
try:
    todos = json.loads(raw)
    assert isinstance(todos, list)
except Exception:
    print("not a list of todos: %r" % raw[:300], file=sys.stderr); sys.exit(1)
print(" ".join(str(t["id"]) for t in todos if t["title"] == "Water the plants"))'; }
# The redeploy above may still be rolling out: the app first answers again.
until_true 180 plants
for id in $(plants); do todo_api web.todo -o /dev/null -X POST "https://web.todo.$DOMAIN/todos/$id/delete"; done
no_plants() { local ids; ids=$(plants) && [ -z "$ids" ]; }
check "alice deletes the todo by mistake"  until_true 30 no_plants
printf 'stack: web\nenvironment: main\nsnapshot: %s\n' "$snap" > "$tmp/restore.yaml"
check "she asks to restore todo's data, a root admin approves" set_config todo restores/web.yaml "$tmp/restore.yaml"
restored() { [ "$(zfs get -H -o value garrison:restored "$todo_ds")" != - ]; }
check "the deployer restores it"           until_true 300 restored
has_plants() { [ -n "$(plants)" ]; }
check "the todo is back"                   until_true 180 has_plants
before() { zfs list -H -t snapshot -o name -d 1 "$todo_ds" | grep -q '@restore-'; }
check "the state before is kept, to undo it" before

echo "# where data is"
# where_is WHO: the Storage page's row of todo's database, as WHO sees it.
where_is() { api_as "$1" /v1/storage | python3 -c '
import json,sys
d=json.load(sys.stdin)
v=[v for v in d["volumes"] if v["unit"]=="todo" and v["app"]=="web.todo" and v["name"]=="todo-db"]
sys.exit(0 if v and v[0]["pool"]=="garrison" and v[0]["used"] > 0 else 1)'; }
check "the Storage page says where todo's database is" until_true 120 where_is alice
not_to_bob() { ! where_is bob; }
check "but not to bob, who is not in todo" not_to_bob

echo "# the user runner's limits"
# A step runs in a container of its own, in the build's pod: a build file
# cannot ask for more (unknown fields fail it), and what a step sees of
# processes is its own.
git_api "" -o /dev/null -X DELETE "$api/repos/todo/escape"
git_api alice -o /dev/null -X PUT -H 'Content-Type: application/json' -d '{}' "$api/repos/todo/escape"
printf 'steps:\n  - name: out\n    image: alpine:3.25\n    options: --pid=host --cap-add SYS_PTRACE\n    run: cat /proc/1/cmdline\n' > "$tmp/out.yaml"
git_post "" "$api/repos/todo/escape/commits" "$(files_json main main "Try to get out" ".garrison/build.yaml=$tmp/out.yaml")" >/dev/null
escape_state() { builds_of "$api/repos/todo/escape" | jval 'd[0]["state"] if d else ""'; }
escape_failed() { escape_state | grep -qx 'failure\|error'; }
check "a build asking for the host's processes fails" until_true 300 escape_failed
printf 'steps:\n  - name: look\n    image: alpine:3.25\n    run: tr "\\\\0" " " < /proc/1/cmdline; echo\n' > "$tmp/look.yaml"
git_post "" "$api/repos/todo/escape/commits" "$(files_json main main "Look around" ".garrison/build.yaml=$tmp/look.yaml")" >/dev/null
look_done() { escape_state | grep -qx 'success\|failure\|error'; }
look_log() { git_api "" "$api/builds/$(builds_of "$api/repos/todo/escape" | jval 'd[0]["id"]')/log"; }
check "a plain step runs"                  until_true 300 look_done
check "and sees its own processes, not the machine's" bash -c '! grep -q "systemd\|/sbin/init" <<<"$0"' "$(look_log)"
git_api "" -o /dev/null -X DELETE "$api/repos/todo/escape"

echo "# hostnames"
# The unit is in every app's address, so an app named like a part of the
# platform is the unit's own: grafana.todo.<domain>, while
# grafana.garrison.<domain> stays Grafana.
printf 'entrypoint: web\nservices:\n  web: { image: traefik/whoami:v1.11, port: 80 }\nenvironments:\n  main: {}\n' > "$tmp/grafana.yaml"
check "a stack named grafana passes review" set_stack todo grafana "$tmp/grafana.yaml"
check "it is deployed at grafana.todo.<domain>" until_true 180 applied_app todo/grafana@main
whoami_at() { web -o - "https://grafana.todo.$DOMAIN/" | grep -q '^Hostname:'; }
check "and answers there"                  until_true 120 whoami_at
check "Grafana is still at grafana.garrison.<domain>" status_is 200 grafana.garrison /api/health 30
check "alice removes it"                   set_stack todo grafana -

echo "# taking an environment down"
check "alice deletes the branch dev"       test "$(git_api alice -o /dev/null -w '%{http_code}' -X DELETE "$repo/branches/dev")" = 204
gone() { app_gone dev-web.todo; }
check "the deployer takes dev-web down" until_true 120 gone
check "its data is kept"                   zfs list garrison/ns/todo/stacks/dev-web/dev-web.todo.todo-db
# main may have been redeployed just before; Traefik follows within seconds.
check "todo keeps running"                 until_true 30 up web.todo

echo "# the dashboard's feed"
apex() { [ "$(web -o /dev/null -w '%{http_code}' "https://garrison.$DOMAIN/")" = 302 ]; }
check "the dashboard is behind the sign-in" until_true 120 apex
check "the domain itself leads to it"      test "$(web -o /dev/null -w '%{redirect_url}' "https://$DOMAIN/inbox")" = "https://garrison.$DOMAIN/inbox"
check "alice opens it"                     until_true 120 home_login alice
check "it shows the push of the fix"       in_feed_soon alice ns=todo 60 "e['kind'] == 'push' and e['commit'] == '$fixed'"
check "and alice's own change, merged in her name" in_feed_soon alice ns=todo 60 "e['kind'] == 'pr-merged' and e['pr'] == ${mynr:-0} and e['actor'] == 'alice'"
check "its pipeline"                       in_feed_soon alice ns=todo 60 "e['kind'] == 'pipeline' and e['commit'] == '$fixed' and e['status'] == 'ok'"
check "and its deploy, once it runs"       in_feed_soon alice ns=todo 90 "e['kind'] == 'deploy' and e['commit'] == '$fixed' and e['status'] == 'ok'"
deploy_id=$(in_feed alice ns=todo "e['kind'] == 'deploy' and e['commit'] == '$fixed'")
deploy_thread() { thread_has alice "$deploy_id" "e['kind'] == 'push'" && thread_has alice "$deploy_id" "e['kind'] == 'pipeline'"; }
check "the deploy's thread holds its push and pipeline" deploy_thread
check "the failed pipeline is a problem"   in_feed alice view=problems "e['kind'] == 'pipeline' and e['commit'] == '$bad'"
check "and the commit waited for its image" in_feed alice ns=todo "e['kind'] == 'deploy' and e['commit'] == '$bad' and e['status'] == 'waiting'"
check "the restore"                        in_feed alice ns=todo "e['kind'] == 'restore' and e['status'] == 'ok'"
check "dev-web taken down"                in_feed alice ns=todo "e['kind'] == 'undeploy' and 'dev-web' in e['title']"
check "the system stacks' deploys, for everyone" in_feed alice "" "e['kind'] == 'deploy' and e['unit'] == '' and 'traefik' in e['title']"
# page_lists: the app's feed of todo, as the API gives it, names the deploy.
page_lists() { local page; page=$(api_as alice "/v1/events?ns=todo&limit=100") && grep -q "deployed todo/web@main at ${fixed:0:7}" <<<"$page"; }
check "the app's feed lists them"          page_lists
on_timeline() { feed alice "/timeline?hours=6&ns=todo" | python3 -c 'import json,sys
d=json.load(sys.stdin); sys.exit(0 if any(e["g"] == "deploy" for e in d["events"]) and all(e["at"] <= d["now"] for e in d["events"]) else 1)'; }
check "and its timeline, as dots in time"  on_timeline
check "bob opens it too"                   until_true 60 home_login bob
check "he sees todo's deploys, as he may read its repos" in_feed bob ns=todo "e['kind'] == 'deploy' and e['commit'] == '$fixed'"

echo "# secrets"
token=$(openssl rand -hex 16)
check "alice sets a secret of todo in the app" test "$(set_secret alice todo smoke-token "$token")" = 200
check "bob may not: he is not in todo"     test "$(set_secret bob todo smoke-token stolen)" = 403
check "an app's page cannot set it"       test "$(api_as alice /v1/secrets/todo/smoke-token -o /dev/null -w '%{http_code}' -X PUT -H "Origin: https://web.todo.$DOMAIN" -H 'Content-Type: application/json' -d '{"value":"forged"}')" = 403
stored() { git_api "" -f "$api/repos/todo/config/raw/secrets/smoke-token.yaml"; }
encrypted() { local f; f=$(stored) && grep -q 'ENC\[AES256_GCM' <<<"$f" && ! grep -q "$token" <<<"$f" && [ "$(grep -c 'recipient: age1' <<<"$f")" = 2 ]; }
check "it is in todo's config, encrypted for todo's key and the recovery key" encrypted
check "with .sops.yaml beside it"          bash -c 'grep -q "age: age1" <<<"$0"' "$(git_api "" "$api/repos/todo/config/raw/.sops.yaml")"
author() { git_api "" "$api/repos/todo/config/commits?path=secrets/smoke-token.yaml&limit=1" | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["author"])'; }
check "committed with alice as its author" test "$(author)" = alice
listed() { local p; p=$(api_as alice "/v1/secrets?ns=todo") && grep -q '"smoke-token"' <<<"$p" && ! grep -q "$token" <<<"$p"; }
check "the page lists it, never its value" listed
check "the feed says alice set it"         in_feed_soon alice ns=todo 30 "e['kind'] == 'secret' and e['actor'] == 'alice' and 'smoke-token' in e['title']"
check "only the deployer holds todo's key" bash -c 'test -s /etc/garrison/sops/todo.txt && [ "$(stat -c %a /etc/garrison/sops)" = 700 ] && ! test -e /etc/garrison/sops/recovery-key.txt'
# Postgres takes its password from the stored secret.
printf 'entrypoint: db\nservices:\n  db:\n    image: postgres:19-alpine\n    port: 5432\n    secrets: [smoke-token]\n    env: { POSTGRES_PASSWORD_FILE: /run/secrets/smoke-token }\nenvironments:\n  main: {}\n' > "$tmp/keyed.yaml"
check "alice adds an app that uses it"     set_stack todo keyed "$tmp/keyed.yaml"
has_value() { [ "$(in_app keyed.todo db cat /run/secrets/smoke-token 2>/dev/null)" = "$1" ]; }
check "the app gets the value"             until_true 240 has_value "$token"
token2=$(openssl rand -hex 16)
check "alice replaces it"                  test "$(set_secret alice todo smoke-token "$token2")" = 200
check "the app is redeployed with the new value" until_true 240 has_value "$token2"
check "alice removes the app"              set_stack todo keyed -
deleted() { [ "$(api_send alice DELETE /v1/secrets/todo/smoke-token)" = 200 ] && ! stored >/dev/null 2>&1; }
check "and deletes the secret"             deleted

echo "# alerts"
health() { kubectl --namespace garrison exec -i deployment/prometheus -- wget -qO- "http://deployer:8090/metrics"; }
check "the deployer tells Prometheus how each service does" grep -q 'garrison_service_replicas_running{unit="todo",app="web",environment="main",stack="web.todo",service="web.todo_web"} 1' <<<"$(health)"
# Postgres without the file of its password exits at once: a service that
# keeps failing.
printf 'entrypoint: db\nservices:\n  db: { image: postgres:19-alpine, port: 5432, env: { POSTGRES_PASSWORD_FILE: /run/secrets/not-there } }\nenvironments:\n  main: {}\n' > "$tmp/crash.yaml"
check "alice adds an app that cannot start" set_stack todo crash "$tmp/crash.yaml"
crash_alert() { kubectl --namespace garrison exec -i deployment/alertmanager -- wget -qO- http://localhost:9093/api/v2/alerts | python3 -c '
import json,sys
sys.exit(0 if any(a["labels"].get("alertname") == "ServiceFailing" and a["labels"].get("service") == "crash.todo_db" for a in json.load(sys.stdin)) else 1)'; }
check "the feed says it does not run, with its log" in_feed_soon alice ns=todo 600 "e['kind'] == 'deploy' and e['status'] == 'failed' and 'todo/crash@main' in e['title'] and 'does not run' in e['title'] and 'not-there' in e['detail']"
check "and never that it is deployed"      not_in_feed alice ns=todo "e['kind'] == 'deploy' and e['status'] == 'ok' and 'todo/crash@main' in e['title']"
check "it raises an alert"                 until_true 400 crash_alert
alerted="e['kind'] == 'alert' and e['status'] == 'failed' and 'crash.todo_db' in e['title'] and e['source'] == 'alerts'"
check "in the feed, for todo's people"     in_feed_soon alice ns=todo 120 "$alerted"
check "alice was told at once"             heard alice 30 "$alerted"
check "not for bob, who is not in todo"    not_in_feed bob ns=todo "e['kind'] == 'alert' and 'crash.todo_db' in e['title']"
check "nor was he told"                    not_heard bob "e['kind'] == 'alert' and 'crash.todo_db' in e['title']" "$(in_feed alice ns=todo "$alerted")"
check "alice removes it"                   set_stack todo crash -
check "the alert resolves"                 in_feed_soon alice ns=todo 300 "e['kind'] == 'alert' and e['status'] == 'ok' and 'crash.todo_db' in e['title']"
echo "# a running build, followed live"
# As the build page does: the API's stream of a build, as alice. The
# platform plays the runner, so that each step comes when the check says.
local bsha bid bpid bstream=$tmp/build-stream.txt
bsha=$(git_api "" "$api/repos/todo/web/commits?ref=main&limit=1" | jval 'd[0]["sha"]')
[ "$(git_post "" "$api/repos/todo/web/builds" "{\"sha\":\"$bsha\",\"branch\":\"main\"}")" = 201 ] && bid=$(jval 'd["id"]' < "$tmp/git-post.json")
check "a build of todo/web starts"         test -n "$bid"
blog() { git_api "" -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: text/plain' --data-binary "$1" "$api/builds/${bid:-0}/log"; }
bstate() { git_api "" -o /dev/null -w '%{http_code}' -X PATCH -H 'Content-Type: application/json' -d "{\"state\":\"$1\"}" "$api/builds/${bid:-0}"; }
blog $'step one\n' >/dev/null; bstate running >/dev/null
api_as alice "/v1/builds/todo/web/${bid:-0}/stream?from=0" -N --max-time 60 > "$bstream" 2>/dev/null & bpid=$!
in_stream() { grep -qF -- "$1" "$bstream"; }
check "alice follows it: what it wrote so far" until_true 15 in_stream '"step one\n"'
check "that it runs"                       grep -q '"state":"running"' "$bstream"
blog $'step two\n' >/dev/null
check "more output comes at once"          until_true 5 in_stream '"step two\n"'
bstate success >/dev/null
check "and its end, with its state"        bash -c 'for i in $(seq 10); do grep -q "event: end" "$0" && grep -q "\"state\":\"success\"" "$0" && exit 0; sleep 0.5; done; exit 1' "$bstream"
kill "$bpid" 2>/dev/null; wait "$bpid" 2>/dev/null
check "everything alice was told of is well-formed" heard_valid alice
}
