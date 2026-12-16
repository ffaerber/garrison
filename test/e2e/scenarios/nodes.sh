# shellcheck shell=bash
# nodes: a second machine, joined by test/vm/steps.sh with `install.sh
# --join` and a larger pool than the main one's, runs an app with data: its
# dataset on its own pool (OpenEBS ZFS LocalPV), snapshots and a restore
# there, its route through Traefik on the main machine, and a move to the
# main machine and back, with its data. The platform stays on the main one
# (docs/nodes.md). Runs on the main machine.
section_nodes() {
echo "# a second machine"
local node main
main=$(kubectl get nodes --selector node-role.kubernetes.io/control-plane --output jsonpath='{.items[0].metadata.name}')
node=$(kubectl get nodes --selector '!node-role.kubernetes.io/control-plane' --output jsonpath='{.items[0].metadata.name}')
check "a second machine joined"            test -n "$node"
check "by the name it was given"           test "$node" = node2
ready() { kubectl wait --for=condition=Ready "node/$node" --timeout 5s >/dev/null 2>&1; }
check "it is ready"                        until_true 180 ready
# on_node COMMAND...: runs COMMAND on the second machine, in the zfs pod
# there (garrison/openebs), in the host's namespaces.
on_node() {
  local pod
  pod=$(kubectl --namespace garrison get pods --selector app=zfs --field-selector "spec.nodeName=$node" --output name) || return 1
  kubectl --namespace garrison exec -i "$pod" -- nsenter -t 1 -m -u -i -n -- "$@"
}
# pods_on NODE: the namespace/name of each pod there and what made it.
pods_on() {
  kubectl get pods --all-namespaces --field-selector "spec.nodeName=$1,status.phase=Running" \
    --output jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name} {.metadata.ownerReferences[0].kind}{"\n"}{end}'
}
collectors() {
  local p
  for p in zfs openebs-zfs-localpv-node node-exporter alloy sandbox-image; do
    pods_on "$node" | grep -q "^garrison/$p-" || { echo "$p does not run there"; return 1; }
  done
}
check "what runs on every machine runs there" until_true 300 collectors
only_daemons() {
  local bad
  bad=$(pods_on "$node" | grep '^garrison/' | grep -v ' DaemonSet$') || true
  [ -z "$bad" ] || { echo "$bad"; return 1; }
}
check "the platform does not run there"    only_daemons
check "Sanoid snapshots its pool"          on_node systemctl is-enabled sanoid.timer

echo "# an app with data goes to the machine with the most free space"
ds=garrison/ns/todo/stacks/notes
put_notes() { printf 'entrypoint: web\nservices:\n  web:\n    image: nginx:1.29-alpine\n    port: 80\n    env: { NOTE: "%s" }\n    volumes: { html: { dataset: html, size: 1Gi, path: /usr/share/nginx/html } }\nenvironments:\n  main: {}\n' "$1" > "$tmp/notes.yaml"; }
put_notes first
check "alice adds the app notes"           set_stack todo notes "$tmp/notes.yaml"
check "the deployer deploys it"            until_true 300 applied_app todo/notes@main
web_node() { kubectl --namespace app-todo-notes get pods --selector garrison.io/service=web --field-selector status.phase=Running --output jsonpath='{.items[0].spec.nodeName}'; }
on_second() { [ "$(web_node)" = "$node" ]; }
check "it runs on the second machine"      until_true 240 on_second
check "its dataset is on that machine's pool" on_node zfs list "$ds/notes.todo.html"
check "with its size as refquota"          test "$(on_node zfs get -H -o value refquota "$ds/notes.todo.html")" = 1G
check "not on the main machine's"          bash -c "! zfs list $ds/notes.todo.html >/dev/null 2>&1"
write() { printf '%s\n' "$1" | in_app notes.todo web sh -c 'cat > /usr/share/nginx/html/index.html'; }
check "alice's page goes into its data"    write 'kept on the second machine'
says_notes() { [ "$(req notes.todo "https://notes.todo.$DOMAIN/" 2>/dev/null)" = "$1" ]; }
check "Traefik on the main machine reaches it" until_true 60 says_notes 'kept on the second machine'
# Another app's pod, on the main machine, does not get past its policy.
ip=$(kubectl --namespace app-todo-notes get pods --selector garrison.io/service=web --output jsonpath='{.items[0].status.podIP}')
cat > "$tmp/probe.yaml" <<YAML
apiVersion: v1
kind: Pod
metadata: { name: probe, namespace: app-todo-todo }
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  nodeSelector: { node-role.kubernetes.io/control-plane: "true" }
  containers: [{ name: probe, image: busybox:1.37, command: [sh, -c, "wget -q -T 5 -O - http://$ip/ && echo REACHED || echo BLOCKED"] }]
YAML
kubectl apply -f "$tmp/probe.yaml" >/dev/null
probe_done() { [ "$(kubectl --namespace app-todo-todo get pod probe -o jsonpath='{.status.phase}')" = Succeeded ]; }
until_true 120 probe_done
check "another app cannot reach it"        bash -c "kubectl --namespace app-todo-todo logs probe | grep -qx BLOCKED"
kubectl --namespace app-todo-todo delete pod probe --wait=false >/dev/null 2>&1

echo "# its snapshots and a restore, on the second machine"
put_notes second
check "alice changes its setting"          set_stack todo notes "$tmp/notes.yaml"
snapped() { on_node zfs list -H -t snapshot -o name -d 1 "$ds" | grep -q '@deploy-'; }
check "the deployer snapshots its data there first" until_true 300 snapped
redeployed() { [ "$(kubectl --namespace app-todo-notes get deployment web -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="NOTE")].value}')" = second ] && on_second; }
check "and deploys it again, on the same machine" until_true 300 redeployed
snap=$(on_node zfs list -H -t snapshot -o name -s creation -d 1 "$ds" | grep '@deploy-' | tail -n1 | cut -d@ -f2)
listed() { python3 -c 'import json,sys; sys.exit(0 if any(s["name"] == sys.argv[1] for s in json.load(open("/var/lib/garrison/deployer/snapshots.json"))["notes.todo"]["snapshots"]) else 1)' "$snap" 2>/dev/null; }
check "the deployer lists it, for list_snapshots" until_true 180 listed
until_true 120 says_notes 'kept on the second machine'
check "alice overwrites her page by mistake" write 'oops'
printf 'stack: notes\nenvironment: main\nsnapshot: %s\n' "$snap" > "$tmp/restore.yaml"
check "she asks to restore it, a root admin approves" set_config todo restores/notes.yaml "$tmp/restore.yaml"
restored() { [ "$(on_node zfs get -H -o value garrison:restored "$ds")" != - ]; }
check "the deployer restores it there"     until_true 300 restored
check "her page is back"                   until_true 180 says_notes 'kept on the second machine'

echo "# the second machine restarts"
on_node systemctl reboot >/dev/null 2>&1 || true
down() { ! ready; }
until_true 120 down
check "it comes back"                      until_true 300 ready
check "and so does the app, with its data" until_true 300 says_notes 'kept on the second machine'
check "still on that machine"              on_second

echo "# it moves to the main machine, with its data, and back"
# A move request in todo's config: the deployer stops notes, sends its
# datasets to the other machine (zfs send), points its volumes there and
# starts it there; the old copy stays, renamed.
on_main() { [ "$(web_node)" = "$main" ]; }
# moved_ok STACK MACHINE: the feed has STACK's move to MACHINE, done.
moved_ok() { in_feed alice ns=todo "e['kind'] == 'move' and e['status'] == 'ok' and e['title'].startswith('moved $1 ') and 'to $2' in e['title']"; }
printf 'stack: notes\nenvironment: main\nto: %s\n' "$main" > "$tmp/move.yaml"
check "alice asks to move notes to the main machine" set_config todo moves/notes.yaml "$tmp/move.yaml"
check "the feed says it moved"             until_true 300 moved_ok notes.todo "$main"
check "it runs on the main machine"        until_true 240 on_main
check "its dataset is on the main machine's pool" zfs list "$ds/notes.todo.html"
check "with its size as refquota"          test "$(zfs get -H -o value refquota "$ds/notes.todo.html")" = 1G
check "and its snapshots"                  bash -c "zfs list -H -t snapshot -o name -d 1 $ds | grep -q '@deploy-'"
check "her page came along"                until_true 180 says_notes 'kept on the second machine'
old_kept() { on_node zfs list -H -o name | grep -q "^$ds\.moved-[0-9-]*/notes.todo.html$"; }
check "the old copy stays there, renamed"  old_kept
# written_back TEXT: TEXT written and served. exec on the deployment may
# reach the old pod while it still stops; then it is written again.
written_back() { write "$1" && until_true 10 says_notes "$1"; }
check "alice writes to it there, and reads it back" until_true 120 written_back 'moved to the main machine'
printf 'stack: notes\nenvironment: main\nto: %s\n' "$node" > "$tmp/move.yaml"
check "she moves it back"                  set_config todo moves/notes.yaml "$tmp/move.yaml"
check "the feed says it moved back"        until_true 300 moved_ok notes.todo "$node"
check "it runs on the second machine again" until_true 240 on_second
check "with what she wrote on the main one" until_true 180 says_notes 'moved to the main machine'

echo "# the todo app moves to the second machine, with its Postgres database"
# todo runs since deploy on the main machine, its database (Postgres) on
# the dataset todo-db, with alice's todo of then. It must stop cleanly and
# start from the copy, with every row.
todo_api() { web -b "$tmp/todo.jar" -H "Origin: https://todo.todo.$DOMAIN" -H 'Content-Type: application/json' "$@"; }
todo_login() {
  sso_login "$tmp/todo.jar" "https://todo.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/todo.html" alice >/dev/null 2>&1
  [ "$(todo_api -o /dev/null -w '%{http_code}' "https://todo.todo.$DOMAIN/api/todos")" = 200 ]
}
check "alice opens todo"                   until_true 120 todo_login
add_todo() { todo_api -X POST -d "{\"title\":\"$1\"}" "https://todo.todo.$DOMAIN/api/todos" | grep -q created_by; }
has_todo() { todo_api "https://todo.todo.$DOMAIN/api/todos" | grep -qF "\"title\":\"$1\""; }
check "her todo of before is there"        has_todo 'Water the plants'
check "she adds one just before the move"  add_todo 'Move the database'
db_node() { kubectl --namespace app-todo-todo get pods --selector garrison.io/service=db --field-selector status.phase=Running --output jsonpath='{.items[0].spec.nodeName}'; }
check "its database runs on the main machine" test "$(db_node)" = "$main"

echo "# data on two machines: refused in review, and by the deployer"
# todo's database is on the main machine. The unit's file browser,
# filebrowser.todo.<domain>, puts the media library on the
# machine with the most room, the second one. Then todo's database mounting
# the media library would need both machines: a pod runs on one.
python3 -c 'import re,sys
print(re.search(r"## Media\n.*?```yaml\n(.*?)```", open(sys.argv[1]).read(), re.S).group(1), end="")' templates/unit-config/README.md > "$tmp/filebrowser.yaml"
check "alice adds the file browser, from the unit README" set_stack todo filebrowser "$tmp/filebrowser.yaml"
check "the deployer deploys it"            until_true 300 applied_app todo/filebrowser@main
check "it answers at its own address, behind the sign-in" status_is 302 filebrowser.todo / 180
fbds=garrison/ns/todo/stacks/filebrowser
check "its database, named for what it holds, is on the second machine" on_node zfs list "$fbds/filebrowser.todo.database"
check "and so is todo's media library"     on_node zfs list garrison/ns/todo/shares/todo.shares.media
gitea_api "" "$hp/config/raw/stacks/todo.yaml" > "$tmp/todo-before.yaml"
# The stack is the agents' (deploy): its database's service is the one
# with the dataset todo-db, however they wrote it.
python3 - "$tmp/todo-before.yaml" > "$tmp/todo-media.yaml" <<'PY'
import sys, yaml
st = yaml.safe_load(open(sys.argv[1]))
for svc in st["services"].values():
    vols = svc.get("volumes") or {}
    if any(isinstance(v, dict) and v.get("dataset") == "todo-db" for v in vols.values()):
        svc["volumes"] = {"library": {"share": "media", "path": "/media"}, **vols}
print(yaml.safe_dump(st, sort_keys=False), end="")
PY
check "the change mounts the media library in todo's database" grep -q 'share: media' "$tmp/todo-media.yaml"
twopr=$(propose_config todo-media "todo's database reads the media library" "stacks/todo.yaml=$tmp/todo-media.yaml")
check "alice proposes it"                  test -n "$twopr"
two_status() { gitea_api "" "$hp/config/commits/$(gitea_api "" "$hp/config/pulls/$twopr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])')/status" | python3 -c '
import json,sys
for s in json.load(sys.stdin).get("statuses") or []:
    if s["context"] == "garrison/approval": print(s["status"], s["description"]); break'; }
two_refused() { two_status | grep -q "^failure .*stacks/todo.yaml: [a-z.-]*todo would mount data of more than one machine"; }
check "its approval check fails, before anyone merges it" until_true 120 two_refused
check "naming both machines"               bash -c 'grep -q "the share media on '"$node"'" <<<"$0" && grep -q "its own data on '"$main"'" <<<"$0"' "$(two_status)"
[ $failed -eq 0 ] || echo "      the check said: $(two_status | head -c 400)"
two_comment() { gitea_api "" "$hp/config/issues/$twopr/comments" | grep -q "moves/todo.yaml with stack: todo, environment: main, to: $node"; }
check "and comments it in full, with the way out: todo to the second machine first" until_true 120 two_comment
# Not even a root admin merges past the check: Gitea's branch rule blocks
# admins' overrides (block_admin_merge_override, members.go).
unmergeable() {
  [ "$(gitea_api "" -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"Do":"merge","force_merge":true}' "$hp/config/pulls/$twopr/merge")" != 200 ] &&
    [ "$(gitea_api "" "$hp/config/pulls/$twopr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["merged"])')" = False ]
}
check "not even a root admin can merge it past the check" unmergeable
# Should such a stack reach main anyway, the deployer's own code refuses
# it, before it changes anything: garrison apply runs the deploy of one
# stack as the deployer does; a file on its own names its stack and unit.
{ printf 'stack: todo\nunit: todo\n'; cat "$tmp/todo-media.yaml"; } > "$tmp/todo-media-alone.yaml"
garrison apply --domain "$DOMAIN" "$tmp/todo-media-alone.yaml" > "$tmp/apply-two.out" 2>&1
check "the deployer's code refuses it too" grep -q "todo would mount data of more than one machine" "$tmp/apply-two.out"
check "and names the way out: todo to the second machine first" grep -q "moves/todo.yaml with stack: todo, environment: main, to: $node" "$tmp/apply-two.out"
check "todo's database still runs on the main machine" test "$(db_node)" = "$main"
check "without the media library"          bash -c "! kubectl --namespace app-todo-todo get deployment db -o yaml | grep -q 'claimName: share-media'"
check "and alice's todos are there"        has_todo 'Move the database'
check "alice closes the pull request"     gitea_api alice -f -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$hp/config/pulls/$twopr"
# As before the change, the deployer has nothing to do and nothing to refuse.
back=$(date -u +%Y-%m-%dT%H:%M:%SZ); sleep 60
check "and the deployer refuses nothing any more" bash -c "! kubectl --namespace garrison logs deployment/deployer --since-time=$back 2>&1 | grep -q 'more than one machine'"
tds=garrison/ns/todo/stacks/todo
# The way out the refusal named, in one change: a migration moves todo's
# own data to the media library's machine, then deploys the stack that
# mounts it; the deployer holds the stack back until the move is done.
printf 'steps:\n  - move: { stack: todo, environment: main, to: %s }\n  - apply: { stack: todo, environment: main }\n' "$node" > "$tmp/migration.yaml"
migpr=$(propose_config todo-media-migration "todo's database moves to the media library, and reads it" "stacks/todo.yaml=$tmp/todo-media.yaml" "migrations/todo-media.yaml=$tmp/migration.yaml")
check "alice proposes the move and the library in one change, as the refusal said" test -n "$migpr"
status_of() { gitea_api "" "$hp/config/commits/$(gitea_api "" "$hp/config/pulls/$1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])')/status" | python3 -c '
import json,sys
for s in json.load(sys.stdin).get("statuses") or []:
    if s["context"] == "garrison/approval": print(s["status"], s["description"]); break'; }
mig_not_refused() { ! status_of "$migpr" | grep -q "more than one machine" && status_of "$migpr" | grep -qE '^(pending|success)'; }
check "its approval check plays the move through: no refusal" until_true 120 mig_not_refused
[ $failed -eq 0 ] || echo "      the check said: $(status_of "$migpr" | head -c 400)"
check "a root admin approves it"           test "$(review config "" "$migpr")" = 200
mig_passes() { status_of "$migpr" | grep -q '^success'; }
check "and the check passes"               until_true 120 mig_passes
check "alice merges it"                    merges config alice "$migpr"
migrated_ok() { in_feed alice ns=todo "e['kind'] == 'migration' and e['status'] == 'ok' and 'migrations/todo-media.yaml done: 2 steps' in e['title']"; }
check "the feed says the migration is done, both steps" until_true 600 migrated_ok
db_there() { [ "$(db_node)" = "$node" ]; }
check "its database runs there"            until_true 300 db_there
check "its dataset is on that machine's pool" on_node zfs list "$tds/todo.todo.todo-db"
check "not on the main machine's any more" bash -c "! zfs list $tds/todo.todo.todo-db >/dev/null 2>&1"
check "every todo came along"              until_true 180 has_todo 'Water the plants'
check "the last one too"                   has_todo 'Move the database'
check "she adds one there"                 add_todo 'Settled in'
check "and it is kept"                     has_todo 'Settled in'
check "with the media library mounted now"  bash -c "kubectl --namespace app-todo-todo get deployment db -o yaml | grep -q 'claimName: share-media'"
check "and the deployer refuses nothing"   bash -c "! kubectl --namespace garrison logs deployment/deployer --since=5m 2>&1 | grep -q 'more than one machine'"
check "Postgres started cleanly from the copy" bash -c "! kubectl --namespace app-todo-todo logs deployment/db --tail=200 2>&1 | grep -qiE 'PANIC|corrupt|invalid record length|could not locate a valid checkpoint'"

echo "# shares between units: cinema reads todo's media library"
# A unit offers a share to others in its publishes.yaml, read-only unless
# it says write; theirs mount it as <unit>/<share>. The approval check and
# the deployer hold them to it, and taking it back unmounts it.
cin=$api/repos/cinema/config
mk_cinema() {
  gitea_api "" -f -o /dev/null -X POST -H 'Content-Type: application/json' -d '{"username":"cinema","visibility":"public"}' "$api/orgs" &&
    gitea_api "" -f -o /dev/null -X POST -H 'Content-Type: application/json' -d '{"name":"config","auto_init":true,"default_branch":"main"}' "$api/orgs/cinema/repos" &&
    gitea_api "" -f -o /dev/null -X POST -H 'Content-Type: application/json' -d '{"message":"Its people","content":"'"$(printf 'admins: [alice]\n' | base64 -w0)"'"}' "$cin/contents/members.yaml"
}
check "a second unit, cinema, with alice its admin" mk_cinema
cinema_admin() {
  local id
  id=$(gitea_api "" "$api/orgs/cinema/teams" | python3 -c 'import json,sys; print(next(t["id"] for t in json.load(sys.stdin) if t["name"]=="admins"))') &&
    gitea_api "" "$api/teams/$id/members" | grep -q '"login":"alice"'
}
check "alice is in its admins"             until_true 120 cinema_admin
printf 'entrypoint: web\nservices:\n  web:\n    image: nginx:1.29-alpine\n    port: 80\n    volumes: { films: { share: todo/media, readonly: true, path: /usr/share/nginx/html } }\nenvironments:\n  main: {}\n' > "$tmp/player.yaml"
playpr=$(REPO=$cin propose_config player "The player shows todo's media" "stacks/player.yaml=$tmp/player.yaml")
check "alice proposes cinema's player, which reads todo's media library" test -n "$playpr"
cin_status() { gitea_api "" "$cin/commits/$(gitea_api "" "$cin/pulls/$playpr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])')/status" | python3 -c '
import json,sys
for s in json.load(sys.stdin).get("statuses") or []:
    if s["context"] == "garrison/approval": print(s["status"], s["description"]); break'; }
unpublished() { cin_status | grep -q "^failure .*mounts todo/media, which todo does not publish to cinema"; }
check "its check fails: todo does not publish it to cinema" until_true 120 unpublished
printf -- '- share: media\n  to: [cinema]\n' > "$tmp/publishes.yaml"
check "todo's admin, alice, publishes its media library to cinema, read-only" set_config todo publishes.yaml "$tmp/publishes.yaml"
check "a root admin approves the player"   test "$(gitea_api "" -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"event":"APPROVED","body":"Looks right."}' "$cin/pulls/$playpr/reviews")" = 200
cin_passes() { cin_status | grep -q '^success'; }
check "and its check passes now"           until_true 180 cin_passes
cin_merge() { [ "$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"Do":"merge"}' "$cin/pulls/$playpr/merge")" = 200 ]; }
check "alice merges it"                    until_true 60 cin_merge
check "the deployer deploys it"            until_true 300 applied_app cinema/player@main
player_node() { kubectl --namespace app-cinema-player get pods --selector garrison.io/service=web --field-selector status.phase=Running --output jsonpath='{.items[0].spec.nodeName}'; }
player_there() { [ "$(player_node)" = "$node" ]; }
check "on the media library's machine"     until_true 180 player_there
check "a film added in todo's file browser" in_app filebrowser.todo web sh -c 'echo "A film of todo" > /srv/film.txt'
check "cinema's player has it"             bash -c 'kubectl --namespace app-cinema-player exec deployment/web -- cat /usr/share/nginx/html/film.txt | grep -q "A film of todo"'
check "and cannot change it: read-only"    bash -c '! kubectl --namespace app-cinema-player exec deployment/web -- sh -c "echo x > /usr/share/nginx/html/film.txt" 2>/dev/null'
printf '[]\n' > "$tmp/publishes.yaml"
check "todo takes it back"                 set_config todo publishes.yaml "$tmp/publishes.yaml"
unmounted() { ! kubectl --namespace app-cinema-player get deployment web -o yaml | grep -q 'claimName: share-todo-media'; }
check "and the deployer unmounts it from the player" until_true 180 unmounted

echo "# copies: each machine's data in the other's pool"
# Root admins ask for them in garrison/config (storage/copies.yaml); the
# deployer sends each machine's garrison/ns, with its snapshots, to the
# other, incrementally after the first, never mounted there.
printf 'copies:\n  - to: { machine: %s }\n    every: 10m\n    keep: 3\n  - to: { machine: %s }\n    every: 10m\n    keep: 3\n' "$node" "$main" > "$tmp/copies.yaml"
copypr=$(REPO=$gc propose_config copies "Copies of each machine's data on the other" "storage/copies.yaml=$tmp/copies.yaml")
check "alice, a root admin, asks for copies between the machines" test -n "$copypr"
check "another root admin approves; she merges" lands "$copypr"
copied_ok() { in_feed alice "" "e['kind'] == 'copy' and e['status'] == 'ok' and e['title'].startswith('copied $1\'s data to $2')"; }
check "the feed says the main machine's data was copied" until_true 300 copied_ok "$main" "$node"
check "and the second machine's"           until_true 300 copied_ok "$node" "$main"
check "todo's database is in the main machine's pool now too, as a copy" until_true 60 zfs list "garrison/copies/$node/ns/todo/stacks/todo/todo.todo.todo-db"
check "with its snapshots"                 bash -c "zfs list -H -t snapshot -o name garrison/copies/$node/ns/todo/stacks/todo/todo.todo.todo-db | grep -q '@copy-'"
check "never mounted there"                test "$(zfs get -H -o value mounted "garrison/copies/$node/ns/todo/stacks/todo/todo.todo.todo-db")" = no
check "and so is notes' page"              zfs list "garrison/copies/$node/ns/todo/stacks/notes/notes.todo.html"
check "the platform's data too: Gitea, Postgres, Keycloak" on_node zfs list "garrison/copies/$main/system"
check "todo's dev database, on the main machine, is on the second as a copy" until_true 60 on_node zfs list "garrison/copies/$main/ns/todo/stacks/dev-todo/dev-todo.todo.todo-db"

echo "# off-site: every machine's data, encrypted, in a restic repository"
# A restic REST server in the cluster stands in for the other place.
kubectl create namespace e2e-offsite >/dev/null 2>&1
kubectl --namespace e2e-offsite apply -f - >/dev/null <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata: { name: backup }
spec:
  selector: { matchLabels: { app: backup } }
  template:
    metadata: { labels: { app: backup } }
    spec:
      automountServiceAccountToken: false
      containers:
        - name: rest
          image: restic/rest-server:0.13.0
          env: [{ name: OPTIONS, value: "--no-auth" }]
          ports: [{ containerPort: 8000 }]
---
apiVersion: v1
kind: Service
metadata: { name: backup }
spec:
  selector: { app: backup }
  ports: [{ port: 8000 }]
YAML
kubectl --namespace e2e-offsite rollout status deployment/backup --timeout 300s >/dev/null 2>&1
backup_ip=$(kubectl --namespace e2e-offsite get service backup --output jsonpath='{.spec.clusterIP}')
check "alice sets the repository's password, a secret of garrison" test "$(set_secret alice garrison offsite-password pw-e2e)" = 200
printf 'offsite:\n  - to: rest:http://%s:8000/garrison\n    password: offsite-password\n    every: 1h\n    keep: { daily: 3 }\n' "$backup_ip" > "$tmp/offsite.yaml"
offpr=$(REPO=$gc propose_config offsite "Off-site backups" "storage/offsite.yaml=$tmp/offsite.yaml")
check "and asks for off-site backups in garrison/config" test -n "$offpr"
check "another root admin approves; she merges" lands "$offpr"
offsite_ok() { in_feed alice "" "e['kind'] == 'offsite' and e['status'] == 'ok' and e['title'].startswith('backed up every machine')"; }
check "the feed says every machine's data is off-site" until_true 600 offsite_ok
restic_in() { kubectl --namespace garrison exec deployment/deployer -- env RESTIC_PASSWORD=pw-e2e restic -r "rest:http://$backup_ip:8000/garrison" "$@"; }
three() { [ "$(restic_in snapshots --json | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')" -ge 3 ]; }
check "one stream per machine and dataset: main's units and platform, the second's units" three
restore() { restic_in dump --host "$main" --path "/$main/ns.zfs" latest "/$main/ns.zfs" | zfs receive -u -x mountpoint -o canmount=off garrison/offsite-restore; }
check "brought back from there, the main machine's data" restore
check "has todo's dev database"            zfs list garrison/offsite-restore/todo/stacks/dev-todo/dev-todo.todo.todo-db
zfs destroy -r garrison/offsite-restore >/dev/null 2>&1
kubectl delete namespace e2e-offsite --wait=false >/dev/null 2>&1

echo "# a repo kept in step with a copy elsewhere"
# mirrors.yaml in a unit's config: the deployer makes the repo's push
# mirror in Gitea, with the token from the unit's secret, which Gitea keeps.
# GitHub is not reached here (the token is made up): the mirror is checked.
check "alice sets a token for GitHub as a secret of todo" test "$(set_secret alice todo github-todo ghp_e2e_made_up)" = 200
printf 'mirrors:\n  - repo: app\n    to: https://github.com/garrison-e2e/todo-app.git\n    token: github-todo\n' > "$tmp/mirrors.yaml"
check "and asks for todo/app to be copied there" set_config todo mirrors.yaml "$tmp/mirrors.yaml"
mirrored() { gitea_api "" "$hp/app/push_mirrors" | grep -q '"remote_address":"https://github.com/garrison-e2e/todo-app.git"'; }
check "Gitea pushes todo/app there after every push" until_true 120 mirrored
token_hidden() { ! gitea_api "" "$hp/app/push_mirrors" | grep -q ghp_e2e; }
check "with the token, which nobody reads back" token_hidden
printf 'mirrors: []\n' > "$tmp/mirrors.yaml"
check "she takes it out"                   set_config todo mirrors.yaml "$tmp/mirrors.yaml"
unmirrored() { ! gitea_api "" "$hp/app/push_mirrors" | grep -q 'todo-app.git'; }
check "and the mirror is gone"             until_true 120 unmirrored

echo "# the Storage dashboard: every machine's pool and data"
# The zfs pod on each machine writes its pools' and datasets' sizes for
# node-exporter (garrison/openebs/zfs-metrics.sh); Grafana's Storage
# dashboard shows them.
prom() { grafana_api "" "$g/api/datasources/proxy/uid/prometheus/api/v1/query?query=$(python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))' "$1")"; }
# prom_has QUERY: Prometheus answers QUERY with at least one series.
prom_has() { prom "$1" | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["data"]["result"] else 1)'; }
check "Prometheus has the main machine's pool size" until_true 240 prom_has "garrison_zfs_pool_size_bytes{machine=\"$main\",pool=\"garrison\"} > 0"
check "and the second machine's"           until_true 240 prom_has "garrison_zfs_pool_size_bytes{machine=\"$node\",pool=\"garrison\"} > 0"
check "todo's database, on the second machine, with its quota" until_true 240 prom_has "garrison_zfs_dataset_quota_bytes{machine=\"$node\",dataset=\"$tds/todo.todo.todo-db\",unit=\"todo\",kind=\"app\"} > 0"
check "the old copy from the move, on the main machine" until_true 240 prom_has "garrison_zfs_dataset_used_bytes{machine=\"$main\",kind=\"moved\",unit=\"todo\"}"
check "the copies are on the dashboard, by unit" until_true 240 prom_has "garrison_zfs_dataset_used_bytes{machine=\"$main\",kind=\"copy\",unit=\"todo\"}"
check "the pools are healthy"              prom_has "min(garrison_zfs_pool_healthy) == 1"
check "Grafana has the Storage dashboard"  test "$(grafana_api "" -o /dev/null -w '%{http_code}' "$g/api/dashboards/uid/garrison-storage")" = 200

echo "# the second machine dies: notes comes back on the main one from its copy"
# The main machine keeps a copy of the second's data (copies, above). The
# second stops, as a machine that died would; a move with from: copy
# brings notes back from that copy (docs/storage.md, "Back from a copy").
copy_of_notes() { zfs list "garrison/copies/$node/ns/todo/stacks/notes/notes.todo.html"; }
check "the main machine keeps a copy of notes' page" until_true 600 copy_of_notes
printf 'stack: notes\nto: %s\nfrom: copy\n' "$main" > "$tmp/move.yaml"
# Once k3s-agent is stopped, nothing reaches the machine through
# Kubernetes (on_node is an exec in a pod there): a timer on it starts the
# agent again, after the checks below have had their time.
on_node sh -c 'systemd-run --unit garrison-test-revive --on-active=480 systemctl start k3s-agent && systemctl stop k3s-agent' >/dev/null 2>&1 || true
down() { ! ready; }
check "the second machine is down"         until_true 180 down
check "alice asks for notes back from its copy" set_config todo moves/notes.yaml "$tmp/move.yaml"
back_ok() { in_feed alice ns=todo "e['kind'] == 'move' and e['status'] == 'ok' and e['title'].startswith('brought notes.todo back on $main')"; }
check "the feed says it is back, and from which snapshot" until_true 300 back_ok
check "its page's dataset is on the main machine" zfs list "$ds/notes.todo.html"
check "the copy stays as it was"           copy_of_notes
# notes_here: her page answers on the main machine; else what it answers.
notes_here() {
  until_true 300 says_notes 'moved to the main machine' && return
  echo "it answers: $(req notes.todo "https://notes.todo.$DOMAIN/" -w ' (%{http_code})' 2>&1 | head -c 300)"; return 1
}
check "her page answers from there"        notes_here
check "the second machine comes back"      until_true 600 ready
}
