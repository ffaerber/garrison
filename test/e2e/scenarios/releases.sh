# shellcheck shell=bash
# releases: a new version of Garrison reaches the installation as changes
# into its garrison/* repos, merged with a change made on the
# machine itself (docs/releases.md).
section_releases() {
echo "# releases"
local rel=$tmp/release port=8765 ip pid pr mine hp=$api/repos/garrison
ip=$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')

# rel_change REPO BRANCH TITLE PATH=FILE...: alice proposes the files to
# garrison/REPO; the local admin, a root admin too, approves, and alice
# merges.
rel_change() {
  local repo=$1 branch=$2 title=$3 n; shift 3
  git_post alice "$hp/$repo/commits" "$(files_json main "$branch" "$title" "$@")" >/dev/null
  n=$(open_change alice "$hp/$repo" "$branch" "$title") || return 1
  set -- "$repo"
  if [ "$1" = config ]; then lands "$n"; return; fi
  review "$1" "" "$n" >/dev/null
  merges "$1" alice "$n"
}
# raw REPO PATH: a file of garrison/REPO's main.
raw() { git_api "" "$hp/$1/raw/$2?ref=main"; }
has_upstream() { local r; for r in "$@"; do has_branch "$hp/$r" upstream || return 1; done; }
# release_pr REPO: the open pull request of the release v9.0.0 in garrison/REPO.
release_pr() { git_api "" "$hp/$1/changes?state=open" | python3 -c '
import json,sys
p=[p for p in json.load(sys.stdin) if p["head"]=="upstream" and p["title"]=="Garrison v9.0.0"]
print(p[0]["number"]) if p else sys.exit(1)'; }
no_release_pr() { ! release_pr "$1"; }
holds() { raw "$1" "$2" | grep -q "$3"; }
first_line_is() { [ "$(raw "$1" "$2" | head -n1)" = "$3" ]; }
head_of() { branch_sha "$hp/$1" "main"; }
deployed_head() { garrison applied | grep -qx "$1 $(head_of "$1")"; }
release_test_up() { [ "$(kubectl --namespace garrison get configmap release-test -o jsonpath='{.data.version}')" = v9.0.0 ]; }
# merge_release REPO: a root admin approves and merges the release's pull request.
merge_release() { local n; n=$(release_pr "$1") && review "$1" "" "$n" >/dev/null && merges "$1" alice "$n"; }

check "every system repo has its branch upstream" has_upstream grafana control-plane traefik

# A change made on this machine: a line in grafana's stack.
raw grafana kubernetes.yaml | sed '1i # changed on this machine' > "$tmp/grafana-mine.yaml"
check "alice changes grafana on this machine" \
  rel_change grafana local-change "A change of this machine's own" "kubernetes.yaml=$tmp/grafana-mine.yaml"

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

printf 'from: http://%s:%s' "$ip" "$port" > "$tmp/releases.yaml"
check "alice points garrison/config at where releases come from" \
  rel_change config releases "Releases from the test server" "releases.yaml=$tmp/releases.yaml"
# The deployer looks at start, then every 6 hours: started again, it looks now.
kubectl --namespace garrison rollout restart deployment/deployer >/dev/null
check "the deployer proposes the release to grafana" until_true 300 release_pr grafana
check "and to its new stack, in a repo made for it" until_true 60 release_pr releasetest
check "but not where nothing changed"      no_release_pr traefik
tagged() { git_api "" "$hp/control-plane/tags" | grep -q '"name":"v9.0.0"'; }
check "the version is tagged"              tagged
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
