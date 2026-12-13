# shellcheck shell=bash
# releases: a new version of Garrison reaches the installation as pull
# requests into its garrison/* repos, merged with a change made on the
# machine itself (docs/releases.md).
section_releases() {
echo "# releases"
local rel=$tmp/release port=8765 ip pid pr mine hp=$api/repos/garrison
ip=$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')

# rel_change REPO BRANCH TITLE OPS: alice proposes the files OPS (a JSON
# list of Gitea's change-files operations) to garrison/REPO; the local
# admin, a root admin too, approves, and alice merges.
rel_change() {
  local n
  gitea_api alice -o /dev/null -X POST -H 'Content-Type: application/json' \
    -d '{"branch":"main","new_branch":"'"$2"'","message":"'"$3"'","files":'"$4"'}' "$hp/$1/contents"
  n=$(gitea_api alice -X POST -H 'Content-Type: application/json' -d '{"head":"'"$2"'","base":"main","title":"'"$3"'"}' \
    "$hp/$1/pulls" | python3 -c 'import json,sys; print(json.load(sys.stdin)["number"])') || return 1
  if [ "$1" = config ]; then lands "$n"; return; fi
  review "$1" "" "$n" >/dev/null
  merges "$1" alice "$n"
}
b64() { printf '%s' "$1" | base64 -w0; }
# raw REPO PATH: a file of garrison/REPO's main.
raw() { gitea_api "" "$hp/$1/raw/$2?ref=main"; }
has_upstream() { local r; for r in "$@"; do [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$hp/$r/branches/upstream")" = 200 ] || return 1; done; }
# release_pr REPO: the open pull request of the release v9.0.0 in garrison/REPO.
release_pr() { gitea_api "" "$hp/$1/pulls?state=open" | python3 -c '
import json,sys
p=[p for p in json.load(sys.stdin) if p["head"]["ref"]=="upstream" and p["title"]=="Garrison v9.0.0"]
print(p[0]["number"]) if p else sys.exit(1)'; }
no_release_pr() { ! release_pr "$1"; }
holds() { raw "$1" "$2" | grep -q "$3"; }
first_line_is() { [ "$(raw "$1" "$2" | head -n1)" = "$3" ]; }
head_of() { gitea_api "" "$hp/$1/branches/main" | python3 -c 'import json,sys; print(json.load(sys.stdin)["commit"]["id"])'; }
deployed_head() { garrison applied | grep -qx "$1 $(head_of "$1")"; }
release_test_up() { [ "$(kubectl --namespace garrison get configmap release-test -o jsonpath='{.data.version}')" = v9.0.0 ]; }
# merge_release REPO: a root admin approves and merges the release's pull request.
merge_release() { local n; n=$(release_pr "$1") && review "$1" "" "$n" >/dev/null && merges "$1" alice "$n"; }

check "every system repo has its branch upstream" has_upstream grafana control-plane traefik

# A change made on this machine: a line in grafana's stack.
mine=$(raw grafana kubernetes.yaml | sed '1i # changed on this machine')
check "alice changes grafana on this machine" \
  rel_change grafana local-change "A change of this machine's own" "[{\"operation\":\"update\",\"path\":\"kubernetes.yaml\",\"content\":\"$(b64 "$mine")\",\"sha\":\"$(gitea_api "" "$hp/grafana/contents/kubernetes.yaml" | python3 -c 'import json,sys; print(json.load(sys.stdin)["sha"])')\"}]"

# The release: this checkout, with a line more in grafana's datasources and
# a stack of its own, served from this machine as GitHub lays releases out.
rm -rf "$rel"; mkdir -p "$rel/tree" "$rel/www/latest/download" "$rel/www/download/v9.0.0"
installer/release.sh v9.0.0 "$rel/out" >/dev/null
tar -xzf "$rel/out/repos.tar.gz" -C "$rel/tree"
echo "# added by release v9.0.0" >> "$rel/tree/grafana/datasources.yaml"
mkdir -p "$rel/tree/releasetest"
printf 'apiVersion: v1\nkind: ConfigMap\nmetadata: { name: release-test }\ndata: { version: v9.0.0 }\n' > "$rel/tree/releasetest/kubernetes.yaml"
tar --sort=name -C "$rel/tree" -czf "$rel/www/download/v9.0.0/repos.tar.gz" .
printf '{"version": "v9.0.0", "sha256": "%s"}\n' "$(sha256sum "$rel/www/download/v9.0.0/repos.tar.gz" | cut -d' ' -f1)" > "$rel/www/latest/download/release.json"
(cd "$rel/www" && exec python3 -m http.server "$port" --bind 0.0.0.0 >/dev/null 2>&1) & pid=$!

check "alice points garrison/config at where releases come from" \
  rel_change config releases "Releases from the test server" "[{\"operation\":\"update\",\"path\":\"releases.yaml\",\"content\":\"$(b64 "from: http://$ip:$port")\",\"sha\":\"$(gitea_api "" "$hp/config/contents/releases.yaml" | python3 -c 'import json,sys; print(json.load(sys.stdin)["sha"])')\"}]"
# The deployer looks at start, then every 6 hours: started again, it looks now.
kubectl --namespace garrison rollout restart deployment/deployer >/dev/null
check "the deployer proposes the release to grafana" until_true 300 release_pr grafana
check "and to its new stack, in a repo made for it" until_true 60 release_pr releasetest
check "but not where nothing changed"      no_release_pr traefik
check "the version is tagged"              test "$(gitea_api "" -o /dev/null -w '%{http_code}' "$hp/control-plane/tags/v9.0.0")" = 200
check "the feed tells of it"               in_feed_soon alice "" 60 'e["kind"] == "release" and "v9.0.0" in e["title"] and "grafana" in e["title"]'

check "a root admin merges grafana's"      merge_release grafana
check "main has the release"               holds grafana datasources.yaml 'added by release v9.0.0'
check "and keeps this machine's change"    first_line_is grafana kubernetes.yaml '# changed on this machine'
check "the deployer deploys it"            until_true 180 deployed_head grafana
check "a root admin merges the new stack's" merge_release releasetest
check "the deployer deploys the new stack" until_true 180 release_test_up

# Taken once: started again, the deployer proposes nothing more.
kubectl --namespace garrison rollout restart deployment/deployer >/dev/null
kubectl --namespace garrison rollout status deployment/deployer --timeout 300s >/dev/null 2>&1
sleep 20
check "a release is taken once"            no_release_pr grafana

kill "$pid" 2>/dev/null || true
}
