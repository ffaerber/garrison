# shellcheck shell=bash
# rollback: a system stack whose new version does not run. Grafana, whose
# updates merge by themselves, goes back to the version before; SearXNG,
# whose updates a person merges, stays as it is, and the feed says so. No
# LLM: the bad versions are written by the platform's account.

# rb_image STACK: the image its Deployment names in the cluster.
rb_image() { kubectl --namespace garrison get deployment "$1" -o jsonpath='{.spec.template.spec.containers[0].image}'; }
# rb_commit STACK FILE MESSAGE: FILE becomes its kubernetes.yaml on main;
# prints the commit.
rb_commit() {
  [ "$(git_post "" "$api/repos/garrison/$1/commits" "$(files_json main main "$3" "kubernetes.yaml=$2")")" = 201 ] ||
    { echo "cannot write $1: $(head -c 300 "$tmp/git-post.json")" >&2; return 1; }
  branch_sha "$api/repos/garrison/$1" main
}
rb_image_is() { [ "$(rb_image "$1")" = "$2" ]; }
rb_applied() { garrison applied | grep -q "^$1 $2"; }

section_rollback() {
  local s good bad
  declare -A was=() sha=() before=()
  echo "# a version that does not exist reaches main of grafana and searxng"
  for s in grafana searxng; do
    was[$s]=$(rb_image $s)
    before[$s]=$(branch_sha "$api/repos/garrison/$s" main)
    git_api "" "$api/repos/garrison/$s/raw/kubernetes.yaml" > "$tmp/$s-good.yaml"
    sed -E "s#(image: $s/$s:)[^ ]+#\1999.1.1#" "$tmp/$s-good.yaml" > "$tmp/$s-bad.yaml"
    sha[$s]=$(rb_commit $s "$tmp/$s-bad.yaml" "Update $s to 999.1.1")
    check "$s: the bad version is on main"      test -n "${sha[$s]}" -a "${sha[$s]}" != "${before[$s]}"
    check "$s: and deployed"                    until_true 180 rb_image_is $s "$s/$s:999.1.1"
  done
  check "Grafana answers all the while"         status_is 200 grafana.garrison /api/health 30

  echo "# ten minutes later"
  check "grafana goes back by itself"           until_true 900 rb_image_is grafana "${was[grafana]}"
  check "to its last good commit"               until_true 60 rb_applied grafana "${before[grafana]}"
  check "the feed tells, with the commit"       until_true 60 in_feed alice "" "e['repo'] == 'grafana' and 'went back' in e['title'] and e['commit'] == '${sha[grafana]}'"
  check "Grafana answers"                       status_is 200 grafana.garrison /api/health 60
  check "searxng: the feed tells"               until_true 300 in_feed alice "" "e['repo'] == 'searxng' and 'does not run' in e['title'] and e['commit'] == '${sha[searxng]}'"
  check "but it is left to a person"            rb_image_is searxng searxng/searxng:999.1.1

  echo "# the deployer starts again: grafana stays at the good version"
  kubectl --namespace garrison rollout restart deployment/deployer >/dev/null
  kubectl --namespace garrison rollout status deployment/deployer --timeout 180s >/dev/null
  sleep 60
  check "the bad version is not tried again"    rb_image_is grafana "${was[grafana]}"

  echo "# main moves on: both are deployed as ever"
  for s in grafana searxng; do
    good=$(rb_commit $s "$tmp/$s-good.yaml" "Back to ${was[$s]}")
    check "$s: the mended main is deployed"     until_true 240 rb_applied $s "$good"
    check "$s: with its version"                rb_image_is $s "${was[$s]}"
    check "$s: and runs"                        kubectl --namespace garrison rollout status deployment/$s --timeout 300s
  done
}
