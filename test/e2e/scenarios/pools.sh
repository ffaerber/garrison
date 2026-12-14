# shellcheck shell=bash
# pools: a machine with a second pool, and an app that keeps one volume on
# it (docs/storage.md, "Volumes choose a class, or a pool"). The second pool
# is a file in the test VM: what kind of disk it is cannot be faked here,
# so the stack names the pool.
section_pools() {
echo "# a second pool"
local img=/var/lib/garrison-test-hdd.img gp=garrison/ns/todo/stacks/gallery hp=hdd/ns/todo/stacks/gallery
if ! zpool list hdd >/dev/null 2>&1; then
  truncate -s 3G "$img"
  zpool create -m none hdd "$img"
fi
zfs list hdd/ns >/dev/null 2>&1 || zfs create -o mountpoint=none hdd/ns
check "the machine has the pool hdd for apps' data" zfs list hdd/ns

echo "# an app with a volume on each pool"
printf 'entrypoint: web\nservices:\n  web:\n    image: nginx:1.29-alpine\n    port: 80\n    volumes:\n      html: { dataset: html, size: 1Gi, path: /usr/share/nginx/html }\n      photos: { dataset: photos, size: 1Gi, pool: hdd, path: /photos }\nenvironments:\n  main: {}\n' > "$tmp/gallery.yaml"
check "alice adds the app gallery"         set_stack todo gallery "$tmp/gallery.yaml"
check "the deployer deploys it"            until_true 300 applied_app todo/gallery@main
check "its page is on the installer's pool" zfs list "$gp/gallery.todo.html"
check "its photos on hdd"                  zfs list "$hp/gallery.todo.photos"
check "with its size as quota"             test "$(zfs get -H -o value quota "$hp/gallery.todo.photos")" = 1G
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
}
