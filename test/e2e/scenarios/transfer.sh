# shellcheck shell=bash
# transfer: todo's app moves to another unit, lab, with its repo, its
# data, a routine and a secret (transfers/<name>.yaml; docs/ontology.md,
# Research and development).
section_transfer() {
echo "# todo's app moves to the unit lab"
up() { [ "$(web -b "$tmp/$1.jar" -o /dev/null -w '%{http_code}' "https://$1.$DOMAIN/healthz")" = 200 ]; }
# app_login HOST: signs alice in to an app once Traefik routes its hostname.
app_login() {
  status_is 302 "$1" / 120 >/dev/null || return 1
  sso_login "$tmp/$1.jar" "https://$1.$DOMAIN/" "$TEST_PASSWORD" "$tmp/$1.html" alice >/dev/null 2>&1
  up "$1"
}
todo_api() { web -b "$tmp/$1.jar" -H "Origin: https://$1.$DOMAIN" -H 'Content-Type: application/json' "${@:2}"; }
check "alice opens todo"                   until_true 120 app_login todo.todo
check "and adds a todo"                    grep -q '"created_by":"alice"' <<<"$(todo_api todo.todo -X POST -d '{"title":"Seal the jars"}' "https://todo.todo.$DOMAIN/api/todos")"
code=$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"username":"lab","visibility":"limited","description":"Our lab: what we try out"}' "$api/orgs")
check "alice makes the unit lab"           test "$code" = 201
has_config() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/repos/lab/config/raw/members.yaml?ref=main")" = 200 ]; }
check "lab has its config"                 until_true 120 has_config
# A routine and a secret of todo's app, which go with it.
gitea_api "" -f "$api/repos/todo/config/raw/routines.yaml" > "$tmp/routines.yaml" 2>/dev/null || : > "$tmp/routines.yaml"
cat >> "$tmp/routines.yaml" <<'YAML'
- agent: sentry
  name: jars
  every: 24h
  owner: alice
  task: Check that todo answers.
YAML
check "todo has a routine for its app"     set_config todo routines.yaml "$tmp/routines.yaml"
feed alice / >/dev/null
secret_set() { [ "$(web -b "$tmp/home-alice.jar" -o /dev/null -w '%{http_code}' -H "Origin: https://$DOMAIN" --data-urlencode action=set --data-urlencode name=jar-token --data-urlencode "value=$1" "https://$DOMAIN/secrets/todo")" = 303 ]; }
token=$(openssl rand -hex 16)
check "and a secret"                       secret_set "$token"
recipients() { gitea_api "" -f "$api/repos/$1/config/raw/secrets/jar-token.yaml" | grep 'recipient: age1' | sort; }
before=$(recipients todo)

printf 'repo: app\nstack: todo\nto: lab\nroutines: [jars]\nsecrets: [jar-token]\n' > "$tmp/transfer.yaml"
# The local admin is a root admin: its approval counts for both units.
check "alice proposes the transfer, approved for todo and lab" set_config todo transfers/todo.yaml "$tmp/transfer.yaml"
check "the feed says it moved"             until_true 300 in_feed alice ns=todo "e['kind'] == 'transfer' and e['status'] == 'ok'"
moved_repo() { gitea_api "" "$api/repos/lab/app" | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["full_name"] == "lab/app" else 1)'; }
check "the repo is lab/app, with its history" moved_repo
lab_stack() { gitea_api "" -f "$api/repos/lab/config/raw/stacks/todo.yaml" | grep -q '{{registry}}/lab/app:'; }
check "its stack is in lab's config, with lab's images" lab_stack
check "and its routine"                    bash -c 'grep -q "name: jars" <<<"$0"' "$(gitea_api "" "$api/repos/lab/config/raw/routines.yaml")"
after() { local r; r=$(recipients lab) && [ -n "$r" ] && [ "$r" != "$before" ]; }
check "and its secret, encrypted for lab"  after
gone_from_todo() {
  local cfg=$api/repos/todo/config/raw
  [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$cfg/stacks/todo.yaml")" = 404 ] &&
    [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$cfg/transfers/todo.yaml")" = 404 ] &&
    [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$cfg/secrets/jar-token.yaml")" = 404 ] &&
    ! gitea_api "" "$cfg/routines.yaml" | grep -q 'name: jars'
}
check "todo's config has none of it left, nor the request" gone_from_todo
lab_image() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/packages/lab/container/app/$(gitea_api "" "$api/repos/lab/app/branches/main" | python3 -c 'import json,sys; print(json.load(sys.stdin)["commit"]["id"][:12])')")" = 200 ]; }
check "its image is in lab's registry"     lab_image
check "the app answers at todo.lab"        until_true 300 app_login todo.lab
check "with alice's todo: its data came along" grep -q 'Seal the jars' <<<"$(todo_api todo.lab "https://todo.lab.$DOMAIN/api/todos")"
check "the old environment is gone"        until_true 120 app_gone todo.todo
data_moved() { [ -z "$(zfs list -H -o name -r garrison/ns/todo/stacks/todo 2>/dev/null)" ] && zfs list -H -o name garrison/ns/lab/stacks/todo/todo.lab.todo-db >/dev/null; }
check "its dataset was renamed, not copied" data_moved
}
