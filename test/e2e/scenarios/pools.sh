# shellcheck shell=bash
# pools: a machine with a second pool, asked for in Git, and an app that
# keeps one volume on it (docs/storage.md, "Pools by kind of disk" and
# "Volumes choose a class, or a pool"). The pool's disk is a file in the
# test VM: what kind of disk it is cannot be faked here, so its kind is not
# checked (Go tests do: TestMakePool), and the stack names the pool.
section_pools() {
echo "# a second pool, asked for in Git"
local disk=/var/lib/garrison/disks/hdd-1.img gp=garrison/ns/todo/stacks/gallery hp=hdd/ns/todo/stacks/gallery main bad pr
main=$(kubectl get nodes --selector node-role.kubernetes.io/control-plane --output 'jsonpath={.items[0].metadata.name}')
mkdir -p /var/lib/garrison/disks && { [ -e "$disk" ] || truncate -s 3G "$disk"; }
printf 'pools:\n  - machine: %s\n    name: hdd\n    layout: mirror\n    disks: [%s]\n' "$main" "$disk" > "$tmp/pools.yaml"
bad=$(REPO=$gc propose_config pools-bad "A mirror of one disk" "storage/pools.yaml=$tmp/pools.yaml")
check "a mirror of one disk is refused by the approval check" until_true 120 gc_approval_is "$bad" failure
git_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$gc/changes/$bad"
printf 'pools:\n  - machine: %s\n    name: hdd\n    disks: [%s]\n    label: the test disk\n' "$main" "$disk" > "$tmp/pools.yaml"
pr=$(REPO=$gc propose_config pools "A pool for bulk data" "storage/pools.yaml=$tmp/pools.yaml")
check "alice asks for the pool hdd; another root admin approves; she merges" lands "$pr"
check "the deployer makes it, with its dataset for apps" until_true 180 zfs list hdd/ns
pool_made() { in_feed alice "" "e['kind'] == 'pool' and e['status'] == 'ok' and e['title'].startswith('made the pool hdd on $main')"; }
check "the feed says so, once it is done" until_true 60 pool_made
# After the feed, as hdd/ns comes a moment before the rest.
check "and its headroom"                   zfs list hdd/reserved
sanoid_has() { kubectl --namespace garrison exec daemonset/zfs --container snapshots -- grep -qF "[$1]" /etc/sanoid/sanoid.conf; }
check "Sanoid snapshots it"                until_true 120 sanoid_has hdd/ns

echo "# a pool on a disk the machine does not have"
printf '  - machine: %s\n    name: ssd-gone\n    disks: [ata-Not_There_123]\n' "$main" >> "$tmp/pools.yaml"
pr=$(REPO=$gc propose_config pools-gone "A pool on a missing disk" "storage/pools.yaml=$tmp/pools.yaml")
check "alice asks for one; it is approved and merged" lands "$pr"
gone() { in_feed alice "" "e['kind'] == 'pool' and e['status'] == 'failed' and 'no such disk' in e.get('detail', '')"; }
check "the feed says the disk is not there" until_true 120 gone
check "and no pool is made"                bash -c '! zpool list ssd-gone >/dev/null 2>&1'

echo "# an app with a volume on each pool"
printf 'entrypoint: web\nservices:\n  web:\n    image: nginx:1.29-alpine\n    port: 80\n    volumes:\n      html: { dataset: html, size: 1Gi, path: /usr/share/nginx/html }\n      photos: { dataset: photos, size: 1Gi, pool: hdd, path: /photos }\nenvironments:\n  main: {}\n' > "$tmp/gallery.yaml"
check "alice adds the app gallery"         set_stack todo gallery "$tmp/gallery.yaml"
check "the deployer deploys it"            until_true 300 applied_app todo/gallery@main
check "its page is on the installer's pool" zfs list "$gp/gallery.todo.html"
check "its photos on hdd"                  zfs list "$hp/gallery.todo.photos"
check "with its size as refquota"          test "$(zfs get -H -o value refquota "$hp/gallery.todo.photos")" = 1G
check "not on the other pool"              bash -c "! zfs list $gp/gallery.todo.photos >/dev/null 2>&1"
running() { [ "$(kubectl --namespace app-todo-gallery get pods --field-selector status.phase=Running --output name | wc -l)" -ge 1 ]; }
until_true 180 running
put_cat() { echo 'a cat' | in_app gallery.todo web sh -c 'cat > /photos/cat.txt'; }
check "a photo goes into its volume"       put_cat
used() { [ "$(zfs get -Hp -o value referenced "$hp/gallery.todo.photos")" -gt 0 ]; }
check "and so onto hdd"                    used

echo "# where it is"
on_hdd() { api_as alice /v1/storage | python3 -c '
import json,sys
d=json.load(sys.stdin)
v={x["name"]: x["pool"] for x in d["volumes"] if x["app"]=="gallery.todo"}
p=[p for p in d["pools"] if p["name"]=="hdd"]
sys.exit(0 if v.get("photos")=="hdd" and v.get("html")=="garrison" and p and p[0]["disks"] else 1)'; }
check "the Storage page shows each volume on its pool" until_true 150 on_hdd

echo "# snapshots and restore, in both pools"
check "alice takes a snapshot"             test "$(api_send alice POST /v1/apps/todo/gallery/snapshot)" = 200
snap=$(zfs list -H -t snapshot -o name -s creation -d 1 "$hp/gallery.todo.photos" | grep '@manual-' | tail -n1 | cut -d@ -f2)
check "it is taken on hdd"                 test -n "$snap"
check "and on the installer's pool"        zfs list "$gp/gallery.todo.html@$snap"
in_app gallery.todo web rm -f /photos/cat.txt
printf 'stack: gallery\nenvironment: main\nsnapshot: %s\n' "$snap" > "$tmp/restore.yaml"
check "she restores it, a root admin approves" set_config todo restores/gallery.yaml "$tmp/restore.yaml"
cat_back() { in_app gallery.todo web cat /photos/cat.txt 2>/dev/null | grep -qx 'a cat'; }
check "the photo is back"                  until_true 300 cat_back

echo "# a disk plugged in while the machine runs (vm_plug, test/vm/vm.sh)"
# spare FIELD: a field of the unused disk, as alice's Storage page has it.
spare() { api_as alice /v1/storage | python3 -c 'import json,sys
d=[s for s in json.load(sys.stdin)["spares"] or [] if s["id"]]
print(d[0][sys.argv[1]]) if len(d) == 1 else sys.exit(1)' "$1"; }
check "alice's Storage page shows it as unused" until_true 240 spare id
local id pool="" kind; id=$(spare id); kind=$(spare kind)
check "and as empty"                       test -z "$(spare holds)"
check "bob, no root admin, is not shown it" bash -c '! grep -q "$1" <<< "$2"' _ "$id" "$(api_as bob /v1/storage)"
told() { in_feed alice "" "e['kind'] == 'disk' and e['title'].startswith('$main has an unused disk: ')"; }
check "the feed tells alice of it"         until_true 180 told
tells() { feed alice "/api/events?limit=500&" | python3 -c 'import json,sys; print(sum(e["kind"] == "disk" for e in json.load(sys.stdin)))'; }
sleep 130 # two more rounds of the report
check "once"                               test "$(tells)" = 1
ask_pool() { api_send "$1" POST /v1/storage/pools "{\"machine\":\"$main\",\"layout\":\"\",\"disks\":[\"$id\"]}"; }
check "bob cannot ask for a pool on it"    test "$(ask_pool bob)" = 403
check "alice asks for one, from the page"  test "$(ask_pool alice)" = 200
pr=$(api_answer alice change)
check "another root admin approves; she merges" lands "$pr"
# made_pool: the name of the new pool, once it has its dataset for apps.
made_pool() {
  local p; [ -n "$kind" ] || return 1
  p=$(zpool list -H -o name | grep "^$kind" | grep -vx hdd | head -n 1)
  [ -n "$p" ] && zfs list "$p/ns" >/dev/null 2>&1 && echo "$p"
}
check "the deployer makes it, named after the disk" until_true 180 made_pool
pool=$(made_pool) # here: check runs its command in a shell of its own
has_disk() { zpool status -P "$pool" | grep -q /dev/; }
check "on that disk"                       has_disk
used_now() { ! spare id && api_as alice /v1/storage | python3 -c 'import json,sys
sys.exit(0 if any(p["name"] == sys.argv[1] for p in json.load(sys.stdin)["pools"]) else 1)' "$pool"; }
check "the Storage page shows the pool, and no unused disk" until_true 180 used_now
}
