# shellcheck shell=bash
# updates: a repo turns on updates of what it is built from in its
# .garrison/upkeep.yaml (merge: auto), and the chain dependency-updates
# keeps it current by itself: the coder finds the old base image, the
# scout its releases, a pull request moves it to a release at least two
# weeks old, its pipeline passes, and the next run merges it. todo's human
# in the loop is off, as its agents must merge.

# upd_prs: todo/speaker's pull requests of the chain, as JSON lines of
# number, state, merged, author, title and head sha.
upd_prs() {
  git_api "" "$hp/speaker/changes?state=all&limit=50" | python3 -c '
import json,sys
for p in json.load(sys.stdin):
    if p["title"].startswith("Update"):
        print(json.dumps({"n": p["number"], "state": p["state"], "merged": p["state"] == "merged", "by": p["author"], "title": p["title"], "sha": p["head_sha"]}))'
}
# upd_first: the chain's first pull request, as upd_prs prints it.
upd_first() { upd_prs | sort | head -1 | grep .; }
upd_field() { python3 -c 'import json,sys; print(json.loads(sys.stdin.read())[sys.argv[1]])' "$1"; }

section_updates() {
  talk_setup || return 0
  hp=$api/repos/todo
  # agents_decide: alice switches the human in the loop off. That is a
  # change of todo/config another person approves (here a root admin);
  # alice merges it, and autonomy.yaml then says the agents decide.
  agents_decide() {
    local n i
    [ "$(api_send alice POST /v1/units/todo/decide '{"decide":"agents"}')" = 200 ] || return 1
    n=$(api_answer alice change)
    if [ "$(api_answer alice done)" != True ]; then
      [ -n "$n" ] && [ "$(approve "" "$api/repos/todo/config" "$n")" = 201 ] || { echo "cannot approve config#$n"; return 1; }
      for i in $(seq 30); do [ "$(merge_at alice "$api/repos/todo/config" "$n")" = 200 ] && break; sleep 2; done
    fi
    decided() { git_api "" -f "$api/repos/todo/config/raw/autonomy.yaml" | grep -q '^decide: agents'; }
    until_true 60 decided || { echo "autonomy.yaml does not say agents (config#$n)"; return 1; }
  }
  check "alice turns the human in the loop off in todo" agents_decide

  echo "# todo/speaker, on an old Alpine, with updates turned on"
  render_app web todo speaker "$tmp/speaker"
  sed -i 's/^FROM alpine:.*/FROM alpine:3.20/' "$tmp/speaker/Dockerfile"
  mkdir -p "$tmp/speaker/.garrison"
  cat > "$tmp/speaker/.garrison/upkeep.yaml" <<'YAML'
# Garrison's upkeep of this repo (docs/agents.md, Upkeep).
updates:
  every: 10m
  merge: auto
  files: [Dockerfile]
  do: Only the final stage's alpine image; leave the golang image as it is.
YAML
  check "the base image is old"             grep -q '^FROM alpine:3.20$' "$tmp/speaker/Dockerfile"
  check "alice pushes todo/speaker"         installer/push-repo.sh --update todo/speaker "$tmp/speaker"
  seen() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT 1 FROM routine_state WHERE key = 'todo/coder/upkeep-speaker-updates'" 2>/dev/null | grep -q 1; }
  check "its updates are a routine of todo"  until_true 300 seen

  echo "# the chain proposes the update, and merges it once its pipeline passed"
  local pr n sha
  check "the coder proposes a newer Alpine"  until_true 2400 upd_first
  pr=$(upd_first); n=$(upd_field n <<<"$pr"); sha=$(upd_field sha <<<"$pr")
  echo "      $(upd_field title <<<"$pr") (#$n, by $(upd_field by <<<"$pr"))"
  check "by the coder's own account"        test "$(upd_field by <<<"$pr")" = agent-todo-coder
  git_api "" "$hp/speaker/raw/Dockerfile?ref=$sha" > "$tmp/speaker-new.Dockerfile"
  newer() { python3 - "$tmp/speaker-new.Dockerfile" <<'PY'
import re, sys
m = re.search(r"^FROM alpine:(\d+)\.(\d+)", open(sys.argv[1]).read(), re.M)
sys.exit(0 if m and (int(m[1]), int(m[2])) > (3, 20) else 1)
PY
  }
  check "it moves Alpine past 3.20"          newer
  check "and leaves the golang image"        grep -q '^FROM golang:1.27-alpine AS source' "$tmp/speaker-new.Dockerfile"
  green() { [ "$(git_api "" "$hp/speaker/checks/$sha" | python3 -c 'import json,sys; c=json.load(sys.stdin) or []; print("success" if c and all(x["state"]=="success" for x in c) else "")')" = success ]; }
  check "its pipeline passes"                until_true 900 green
  merged() { upd_prs | grep -q "\"n\": $n, \"state\": \"merged\", \"merged\": true"; }
  check "a later run merges it, by itself"   until_true 1800 merged
  main_newer() { git_api "" "$hp/speaker/raw/Dockerfile?ref=main" > "$tmp/speaker-new.Dockerfile" && newer; }
  check "main has the newer Alpine"          main_newer
  check "the feed has the chain's runs"      in_feed alice ns=todo "e['kind'] == 'routine' and 'upkeep-speaker-updates' in str(e)"
}
