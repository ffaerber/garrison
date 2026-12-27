# shellcheck shell=bash
# rename: the main machine gets a new name after the installation, as a
# request in garrison/config a root admin approves (docs/nodes.md, "Names").
# The machine restarts under it; todo keeps its data.
#
# In two parts (PART): the restart ends the pod the scenario runs in, and the
# second runs in the one on the new node (step_rename in test/vm/steps.sh).
section_rename() {
local new=tidworth kept=/home/ubuntu/rename
case ${PART:-} in before|after) "rename_$PART" ;; *) bad "PART is before or after the restart (test/vm/steps.sh)" ;; esac
}

main_machine() { kubectl get nodes --selector node-role.kubernetes.io/control-plane --output jsonpath='{.items[0].metadata.name}'; }
# sql QUERY: QUERY in the todo app's database, as its own user and database
# (POSTGRES_USER, POSTGRES_DB in the db container: the agents name them).
sql() { in_app todo.todo db sh -c 'psql -U "$POSTGRES_USER" -d "${POSTGRES_DB:-$POSTGRES_USER}" -tAc "$1"' sh "$1" 2>/dev/null | tr -d '[:space:]'; }
# todos: how many rows the todo app's table holds. The agents wrote the
# app, so the table is the one whose name has "todo" in it, in their database.
todos() {
  local t
  t=$(sql "select table_name from information_schema.tables where table_schema = 'public' and table_name like '%todo%' order by length(table_name) limit 1")
  [ -n "$t" ] && sql "select count(*) from \"$t\""
}
# The clone's database may still be starting.
has_todos() { rows=$(todos); [ "${rows:-0}" -ge 1 ]; }
# workspaces: the folders of the chats' sandboxes on the system's disk.
workspaces() { ls /var/lib/garrison/local-path 2>/dev/null | sort; }

rename_before() {
echo "# a new name for the main machine"
local old rows
old=$(main_machine)
check "todo has its todos before"          until_true 180 has_todos
rows=$(todos)
rm -rf "$kept"; mkdir -p "$kept"
printf '%s' "$old" > "$kept/old"; printf '%s' "$rows" > "$kept/rows"; workspaces > "$kept/workspaces"
check "the agents' chats have workspaces"  test -s "$kept/workspaces"

printf 'from: %s\nto: Tidworth\n' "$old" > "$tmp/bad.yaml"
refused() { ! set_config garrison machines/renames/bad.yaml "$tmp/bad.yaml" >/dev/null 2>&1; }
check "a name that cannot be a machine's is refused" refused

printf 'from: %s\nto: %s\n' "$old" "$new" > "$tmp/rename.yaml"
check "alice asks for it, a root admin approves" set_config garrison machines/renames/tidworth.yaml "$tmp/rename.yaml"
}

rename_after() {
local old rows
old=$(cat "$kept/old") rows=$(cat "$kept/rows")
has_node() { kubectl get node "$1" >/dev/null 2>&1; }
ready() { kubectl wait --for=condition=Ready "node/$new" --timeout 5s >/dev/null 2>&1; }
gone() { ! has_node "$old"; }
check "the machine comes back as $new"     until_true 600 ready
check "and the old name is gone"           until_true 600 gone
check "its host name is $new"              test "$(hostname)" = "$new"

echo "# everything back, on the new name"
# The API is behind the sign-in: asked as alice, it names her. Her session
# did not outlive the restart (its token is refreshed every minute, which
# failed while Keycloak was away): until it answers, she signs in again.
rm -f "$tmp/home-alice.jar"
platform_up() { grep -q '"person":"alice"' <<<"$(api_as alice /v1/me)" || { rm -f "$tmp/home-alice.jar"; return 1; }; }
check "the platform answers again"         until_true 600 platform_up
owners() { kubectl get zfsvolumes.zfs.openebs.io --namespace garrison --output jsonpath='{range .items[*]}{.spec.ownerNodeID}{"\n"}{end}' | sort -u; }
owners_new() { [ "$(owners)" = "$new" ]; }
check "every volume names the new machine" until_true 120 owners_new
bound() { [ -z "$(kubectl get persistentvolumeclaims --all-namespaces --output jsonpath='{range .items[?(@.status.phase!="Bound")]}{.metadata.name}{"\n"}{end}')" ]; }
check "every claim is bound again"         until_true 300 bound
same_rows() { [ "$(todos)" = "$rows" ]; }
check "todo has the same todos"            until_true 300 same_rows
check "the chats' workspaces are still there" diff "$kept/workspaces" <(workspaces)
tools_gone() { ! kubectl get namespace garrison-machine >/dev/null 2>&1 && ! kubectl get clusterrole garrison-machine >/dev/null 2>&1; }
check "what renamed it is gone, with its rights over the machine" until_true 180 tools_gone
check "todo answers"                       status_is 302 todo.todo / 300
on_new() { api_as alice /v1/storage | python3 -c '
import json,sys
d=json.load(sys.stdin)
sys.exit(0 if d["pools"] and all(p["machine"]==sys.argv[1] for p in d["pools"]) else 1)' "$new"; }
f0=$failed
check "the Storage page names $new"        until_true 300 on_new
[ "$failed" = "$f0" ] ||
  # Where Prometheus looks for the machines' metrics, when it does not see
  # the new name: node-exporter's pods and the addresses its name gives.
  { kubectl --namespace garrison get pods --selector app=node-exporter --output wide
    kubectl --namespace garrison get endpointslices --selector kubernetes.io/service-name=node-exporter --output yaml | grep -E 'ip|nodeName|ready'
    kubectl get nodes --output custom-columns=NAME:.metadata.name,CIDR:.spec.podCIDR
    cat /proc/1/root/run/flannel/subnet.env; }
check "the feed tells of it"               in_feed_soon alice "" 120 'e["kind"] == "rename" and e["status"] == "ok" and "tidworth" in e["title"]'
}
