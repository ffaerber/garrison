# shellcheck shell=bash
# sysupdate: the agents update one of Garrison's own services by
# themselves. Grafana runs an older release of its major version, and its
# repo has its updates looked at every 10 minutes instead of every week:
# the coder and the scout find the newest release that is at least two
# weeks old, the coder proposes and merges it with the right the repo's
# merge: auto gives, the deployer deploys it, and Grafana still shows what
# Prometheus measures.

# The release it starts from: older than two weeks, with newer ones in its
# major version.
su_from=13.3.2

su_repo=$api/repos/garrison/grafana
su_image() { kubectl --namespace garrison get deployment grafana -o jsonpath='{.spec.template.spec.containers[0].image}'; }
su_runs() { kubectl --namespace garrison rollout status deployment/grafana --timeout "${1:-300}s"; }
# su_changes: the chain's changes of garrison/grafana numbered above
# $su_last, oldest first, one JSON object a line.
su_changes() {
  git_api "" "$su_repo/changes?state=all&limit=50" | python3 -c '
import json,sys
for c in sorted(json.load(sys.stdin) or [], key=lambda c: c["number"]):
    if c["number"] > int(sys.argv[1]) and c["title"].startswith("Update"):
        print(json.dumps({"n": c["number"], "state": c["state"], "by": c["author"], "title": c["title"], "sha": c["head_sha"]}))' "${su_last:-0}"
}
su_first() { su_changes | head -1 | grep .; }
su_field() { python3 -c 'import json,sys; print(json.loads(sys.stdin.read())[sys.argv[1]])' "$1"; }
su_merged() { su_changes | grep "\"n\": $1," | grep -q '"state": "merged"'; }
# su_old_enough TAG: Docker Hub has had grafana:TAG for two weeks, less a
# day, by which the project's own pages may date it earlier.
su_old_enough() {
  curl -fsS --max-time 30 "https://hub.docker.com/v2/repositories/grafana/grafana/tags/$1" | python3 -c '
import json,sys
from datetime import datetime, timedelta, timezone
at = datetime.fromisoformat(json.load(sys.stdin)["last_updated"].replace("Z", "+00:00"))
print("published", at.date())
sys.exit(0 if datetime.now(timezone.utc) - at >= timedelta(days=13) else 1)'
}
su_newer() { python3 -c '
import sys
a, b = ([int(x) for x in v.split(".")] for v in sys.argv[1:])
sys.exit(0 if len(b) == 3 and b[0] == a[0] and b > a else 1)' "$su_from" "$1"; }
# su_shows: Grafana answers a query of Prometheus' data.
su_shows() {
  grafana_api "" -X POST -H 'Content-Type: application/json' \
    -d '{"queries":[{"refId":"A","datasource":{"uid":"prometheus"},"expr":"up","instant":true}],"from":"now-5m","to":"now"}' "$g/api/ds/query" |
    python3 -c 'import json,sys; f=json.load(sys.stdin)["results"]["A"]["frames"]; sys.exit(0 if f and f[0]["data"]["values"] else 1)'
}

section_sysupdate() {
  if [ ! -s "$ETC/llm-api-key" ]; then
    echo "skip  no LLM key in $ETC/llm-api-key"
    return 0
  fi
  local c n sha tag
  echo "# Grafana on an older release, its updates looked at every 10 minutes"
  su_last=$(git_api "" "$su_repo/changes?state=all" | python3 -c 'import json,sys; print(max([c["number"] for c in json.load(sys.stdin) or []], default=0))')
  git_api "" "$su_repo/raw/kubernetes.yaml" | sed -E "s#(image: grafana/grafana:)[^ ]+#\1$su_from#" > "$tmp/su-old.yaml"
  git_api "" "$su_repo/raw/.garrison/upkeep.yaml" | sed -E 's/^( +every:).*/\1 10m/' > "$tmp/su-upkeep.yaml"
  check "its updates merge by themselves"     grep -qE '^ +merge: auto' "$tmp/su-upkeep.yaml"
  check "both are on its main"                test "$(git_post "" "$su_repo/commits" "$(files_json main main "Grafana $su_from, looked at every 10 minutes" "kubernetes.yaml=$tmp/su-old.yaml" ".garrison/upkeep.yaml=$tmp/su-upkeep.yaml")")" = 201
  su_old() { [ "$(su_image)" = "grafana/grafana:$su_from" ]; }
  check "the older release is deployed"       until_true 240 su_old
  check "and runs"                            su_runs 600
  check "Grafana shows Prometheus' data"      until_true 180 su_shows

  echo "# the agents find the newer release, propose it and merge it"
  check "the coder proposes an update"        until_true 3600 su_first
  c=$(su_first) || return 0
  n=$(su_field n <<<"$c"); sha=$(su_field sha <<<"$c")
  echo "      $(su_field title <<<"$c") (#$n, by $(su_field by <<<"$c"))"
  check "by its own account"                  test "$(su_field by <<<"$c")" = agent-garrison-coder
  git_api "" "$su_repo/raw/kubernetes.yaml?ref=$sha" > "$tmp/su-new.yaml"
  tag=$(sed -nE 's#^ *image: grafana/grafana:([^ ]+).*#\1#p' "$tmp/su-new.yaml")
  check "to a newer 13.x release ($tag)"      su_newer "$tag"
  check "at least two weeks old"              su_old_enough "$tag"
  check "and nothing else changes"            diff <(sed -E 's#(image: grafana/grafana:).*#\1#' "$tmp/su-old.yaml") <(sed -E 's#(image: grafana/grafana:).*#\1#' "$tmp/su-new.yaml")
  # The same run merges it; if it did not, the next one does.
  check "it is merged without a person"       until_true 2400 su_merged "$n"

  echo "# it is deployed, and does its work"
  su_deployed() { [ "$(su_image)" = "grafana/grafana:$tag" ]; }
  check "the new release is deployed"         until_true 240 su_deployed
  check "and runs"                            su_runs 600
  su_says() { grafana_api "" "$g/api/health" | grep -qE "\"version\": *\"${tag//./\\.}\""; }
  check "Grafana says it is that release"     until_true 60 su_says
  check "it still shows Prometheus' data"     until_true 180 su_shows
  check "the feed has the chain's run"        in_feed alice "" "e['kind'] == 'routine' and 'upkeep-grafana-updates' in str(e)"
  # The deployer goes back within 10 minutes from one that does not run.
  sleep 660
  check "ten minutes later it still runs"     su_deployed
  check "the deployer did not go back"        not_in_feed alice "" "e['repo'] == 'grafana' and 'went back' in e['title']"
}
