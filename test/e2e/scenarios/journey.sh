# journey: an app with code of its own goes from nothing to main, the way
# people do it: alice asks the agents in the app to make the unit,
# the repo and the stack, merges in the app, has an agent add due dates on
# dev, looks at dev, and merges dev into main. Talks to the real LLM; the
# checks look at what happened in the Git server, the registry and the cluster, and
# at the pages themselves. Sourced by smoke.sh, whose helpers it uses.

section_journey() {
echo "# journey: lab/example, from nothing to main, through the agents"
lab=$api/repos/lab
# page NAME: the page at https://NAME.<domain>, as alice: the todo app is
# behind the sign-in, so she signs in when it asks her to.
page() {
  local out
  out=$(web -b "$tmp/lab-$1.jar" "https://$1.$DOMAIN/")
  if ! grep -q '<h1>' <<<"$out"; then
    sso_login "$tmp/lab-$1.jar" "https://$1.$DOMAIN/" "$TEST_PASSWORD" "$tmp/lab-$1.html" alice >/dev/null 2>&1
    out=$(web -b "$tmp/lab-$1.jar" "https://$1.$DOMAIN/")
  fi
  printf '%s' "$out"
}
# head_of_lab REPO BRANCH: the commit a branch of lab/REPO is at.
head_of_lab() { branch_sha "$lab/$1" "$2"; }
# lab_pr REPO AUTHOR BASE FILE: the newest open pull request of lab/REPO by AUTHOR into BASE that changes FILE.
lab_pr() {
  local n
  for n in $(git_api "" "$lab/$1/changes?state=open&limit=20" | python3 -c '
import json,sys
for p in sorted(json.load(sys.stdin), key=lambda p: -p["number"]):
    if p["author"] == sys.argv[1] and p["base"] == sys.argv[2]: print(p["number"])' "$2" "$3" 2>/dev/null); do
    git_api "" "$lab/$1/changes/$n/files" | grep -q "\"path\":\"$4\"" && { echo "$n"; return 0; }
  done
  return 1
}
lab_merge() { git_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{}' "$lab/$1/changes/$2/merge"; }
check "alice signs in to the app"          until_true 120 home_login alice

echo "# alice has the operator make the unit and the repo"
# In alice's words, as someone who does not know Garrison would ask; the
# retry below says it in Garrison's (docs/scenarios.md, "Ask as people do").
# Garrison has no example app: its agents write the todo list, in a unit
# new enough that they decide by themselves. In one repo, as alice asks:
# a todo list is otherwise two (the pattern web-app, the scenario webapp),
# and this journey is about how a change goes to main, not the app's shape.
answer=$(ASK_WAIT=1800 ask_agent garrison alice "We would like a space of our own for our experiments, called lab, and in it a simple todo list we can use, called example, all in that one repo: a page headed Todo, on a light grey background (#f6f7f9), where we add todos and tick them off. Only write it for now: we put it online ourselves later. Go ahead, no need to ask me anything.")
lab_made() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$api/units/lab")" = 200 ]; }
# example_made: the todo list is written, on main: its page has the heading.
example_made() { git_api "" -f "$lab/example/raw/page.html?ref=main" | grep -qiE '<h1[^>]*>[[:space:]]*Todo'; }
# The unit decides by itself, so the coder may merge its change. Where it is
# left to alice, she merges it, as a person would.
mine=
until_true 240 example_made || { mine=$(lab_pr example alice main page.html) && lab_merge example "$mine" >/dev/null; }
[ -z "$mine" ] || echo "      the agents left lab/example#$mine to alice, and she merged it"
until_true 960 example_made
if ! lab_made || ! example_made; then
  printf 'retry the agents did not do both; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ASK_WAIT=1800 ask_agent garrison alice "Please go ahead now: create_unit lab if it is missing, create_repo example in lab with template web, and have the coder write the todo list in it: page.html headed <h1>Todo</h1>, with --bg: #f6f7f9, a form to add a todo and a button to tick one off, the todos in Postgres; then merge the coder's pull request once its checks pass, as lab decides by itself.")
  until_true 1800 example_made
fi
check "it makes the unit lab, as alice" lab_made
check "and the todo list lab/example, written by the agents" example_made
check "with its pipeline"                  test "$(git_api "" -o /dev/null -w '%{http_code}' "$lab/example/raw/.garrison/build.yaml")" = 200
started_first() { git_api "" "$lab/example/commits?ref=main&limit=50" | python3 -c 'import json,sys; c=json.load(sys.stdin); print(c[-1]["author"] if c else "")'; }
check "started as alice"                   test "$(started_first)" = alice
# lab_said TEXT...: an agent told alice every TEXT, in a chat of hers.
lab_said() { said_to alice "$@"; }
# The unit is new: the commander welcomes alice where units are made, with
# its page in the app.
check "the commander welcomes alice, with lab's page and what to ask" until_true 120 lab_said "Welcome to lab" "https://app.garrison.$DOMAIN/u/lab"
# lab is new, so its agents decide by themselves; this journey is about
# people approving, so alice turns the human in the loop on.
check "alice turns the human in the loop on in lab" human_on lab
main1=$(head_of_lab example main)
built() { [ "$(image_of lab/example "${1:0:12}")" = 200 ]; }
check "the pipeline builds main's image"   until_true 900 built "$main1"

echo "# alice has the operator, about lab, propose the stack; the admin approves; alice merges in the app"
answer=$(ask_agent lab alice "Please put our todo list example online, only for us behind our sign-in, and a second copy called dev where we try changes first. Go ahead, no need to ask me anything.")
spr=$(lab_pr config alice main stacks/example.yaml)
if [ -z "$spr" ]; then
  printf 'retry the operator proposed no stack; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent lab alice "Please propose stacks/example.yaml in lab/config now with propose_change: the yaml block of the README.md of lab/example, as it is.")
  spr=$(lab_pr config alice main stacks/example.yaml)
fi
check "it proposes stacks/example.yaml, as alice" test -n "$spr"
# Through the commander, which passes the operator's answer on: its card.
check "the answer links the pull request"  grep -qE "https://(garrison\.$DOMAIN/c/lab/config/|git\.garrison\.$DOMAIN/lab/config/changes/)${spr:-0}\b" <<<"$answer"
git_api "" "$lab/config/raw/stacks/example.yaml?ref=$(git_api "" "$lab/config/changes/${spr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])' 2>/dev/null)" > "$tmp/example.yaml"
check "one the deployer takes"             garrison validate --in lab "$tmp/example.yaml"
check "with main and dev, both behind the sign-in" python3 -c 'import sys,yaml; e=yaml.safe_load(open(sys.argv[1]))["environments"]; sys.exit(0 if set(e) >= {"main","dev"} and all((v or {}).get("private") for v in e.values()) else 1)' "$tmp/example.yaml"
check "a root admin who did not write it approves" test "$(git_api "" -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"state":"approved","body":"Looks right."}' "$lab/config/changes/${spr:-0}/reviews")" = 201
stack_ok() {
  git_api "" "$lab/config/checks/$(git_api "" "$lab/config/changes/${spr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])')" | python3 -c '
import json,sys
sys.exit(0 if any(s["context"] == "garrison/approval" and s["state"] == "success" for s in json.load(sys.stdin) or []) else 1)'
}
check "the approval check passes"          until_true 120 stack_ok
# alice merges it on its card in the app, the link the operator gave her
# (the dashboard's /c/... sends her there), as the app does: through the API.
card() { api_as alice "/v1/changes/lab/config/${spr:-0}"; }
check "alice signs in"                     until_true 60 home_login alice
check "the link opens the card in the app" test "$(feed alice "/c/lab/config/${spr:-0}" -o /dev/null -w '%{redirect_url}')" = "https://app.garrison.$DOMAIN/c/lab/config/${spr:-0}"
waits_for_alice() { api_as alice /v1/inbox | python3 -c '
import json,sys
n = int(sys.argv[1])
sys.exit(0 if any(c["unit"] == "lab" and c["repo"] == "config" and c["number"] == n for c in json.load(sys.stdin)["changes"]) else 1)' "${spr:-0}"; }
check "it waits for her in her inbox"      waits_for_alice
# Her own, needing no other approval: the app offers Merge.
check "hers to merge"                      python3 -c 'import json,sys; c=json.loads(sys.argv[1]); sys.exit(0 if c["mine"] or c["no_approval"] else 1)' "$(card)"
check "its card says what it changes, in plain words" python3 -c '
import json,sys
c = json.loads(sys.argv[1])
sys.exit(0 if c["deploys"] and any("how the app example is deployed" in f["what"] for f in c["files"]) else 1)' "$(card)"
check "a merge from another site is refused" test "$(api_as alice "/v1/changes/lab/config/${spr:-0}/merge" -o /dev/null -w '%{http_code}' -X POST -H "Origin: https://example.lab.$DOMAIN")" = 403
check "alice merges it"                    until_true 60 api_merged alice lab config "${spr:-0}"
check "the card says it is merged"         python3 -c 'import json,sys; sys.exit(0 if json.loads(sys.argv[1])["merged"] else 1)' "$(card)"
check "the feed says she merged it in the app" in_feed_soon alice ns=lab 60 "e['title'] == 'alice merged lab/config#${spr:-0} in the app'"
check "the operator tells alice that it is merged" until_true 120 lab_said "lab/config#${spr:-0}" "is merged, by alice" "I will say here when it is deployed"
deployed() { garrison applied | grep -q "^app lab/example@$1 $2 "; }
check "the deployer deploys main"          until_true 600 deployed main example.lab
shows() { page "$1" | grep -qF -- "$2"; }
heading() { page "$1" | grep -qiE '<h1[^>]*>[[:space:]]*Todo'; }
check "https://example.lab.$DOMAIN shows the todo list" until_true 300 heading example.lab
check "on its light grey"                  shows example.lab "#f6f7f9"
check "the operator says there that it is live" until_true 120 lab_said "lab/config#${spr:-0}" "is live: https://example.lab.$DOMAIN"

echo "# alice makes the branch dev; it deploys at dev-example"
# Nobody merges for this: the stack names dev as an environment, so the
# deployer deploys the branch once it exists, from the image of its commit,
# which main's build made already. alice is lab's only person, so she
# pushes and merges in its repos freely.
check "alice makes dev from main"          make_branch alice "$lab/example" dev
check "the deployer deploys dev"           until_true 900 deployed dev dev-example.lab
check "https://dev-example.lab.$DOMAIN shows the todo list" until_true 300 heading dev-example.lab

echo "# alice has the operator, about lab, add due dates on dev"
answer=$(ask_agent lab alice "In the dev copy of our todo list example, let us give a todo a due date when we add it, and show the date beside it. It may be left empty, and the todos we have must stay. Only there for now. Go ahead, no need to ask me anything.")
cpr=$(lab_pr example alice dev page.html)
if [ -z "$cpr" ]; then
  printf 'retry the operator proposed no change; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent lab alice "Please propose it now: lab/example on branch dev, an optional due date (an input of the type date in the form of page.html, a new column added at start), as a pull request with base dev.")
  cpr=$(lab_pr example alice dev page.html)
fi
check "it proposes it for dev, as alice"   test -n "$cpr"
check "alice merges it into dev"  test "$(lab_merge example "${cpr:-0}")" = 200
# dated NAME: the page at NAME has a field for a date, for signed-in alice.
dated() { page "$1" | grep -qiE '<input[^>]*type="?date'; }
# A test the agents wrote for the page as it was, and did not change with it,
# fails dev's build. The agent then goes on by itself and proposes the fix,
# which waits for alice: she merges it, as a person would.
fix=
dated_on_dev() {
  dated dev-example.lab && return 0
  [ -n "$fix" ] || ! fix=$(lab_pr example alice dev '[^"]*_test.go') || [ "$(lab_merge example "$fix")" = 200 ] || fix=
  [ -z "$fix" ] || echo "$fix" > "$tmp/fix-merged"
  return 1
}
check "dev-example takes due dates"        until_true 900 dated_on_dev
[ ! -s "$tmp/fix-merged" ] || echo "      after the agent's own fix of the app's test, lab/example#$(cat "$tmp/fix-merged"), merged by alice"
not_dated() { heading example.lab && ! dated example.lab; }
check "example, on main, is still as it was" not_dated

echo "# alice proposes dev for main and merges it"
mpr=$(open_change alice "$lab/example" dev "Due dates for our todos")
check "alice opens the change from dev to main" test -n "$mpr"
check "alice merges it"                    test "$(lab_merge example "${mpr:-0}")" = 200
check "example, on main, takes due dates"  until_true 900 dated example.lab
check "alice opens her dashboard"          until_true 60 home_login alice
check "its feed shows lab's deploys"       in_feed alice ns=lab "e['kind'] == 'deploy' and e['status'] == 'ok'"

echo "# the dashboard's Apps list has the new unit's app, by itself"
# in_apps WHO CONDITION: the dashboard's /api/apps, as WHO, holds an app for
# which the Python CONDITION on a holds.
in_apps() {
  feed "$1" /api/apps | python3 -c '
import json,sys
sys.exit(0 if any(eval(sys.argv[1]) for a in json.load(sys.stdin)) else 1)' "$2"
}
check "it lists lab's example on main, up"  until_true 60 in_apps alice "a['unit'] == 'lab' and a['app'] == 'example' and a['environment'] == 'main' and a['state'] == 'up' and a['urls'] == ['https://example.lab.$DOMAIN/']"
check "and its dev environment"             in_apps alice "a['unit'] == 'lab' and a['app'] == 'example' and a['environment'] == 'dev' and a['urls'] == ['https://dev-example.lab.$DOMAIN/']"
check "and Garrison's own, such as Grafana" in_apps alice "a['unit'] == 'garrison' and 'https://grafana.garrison.$DOMAIN/' in a['urls']"
check "the dashboard's Apps page is the app's" test "$(feed alice /apps -o /dev/null -w '%{redirect_url}')" = "https://app.garrison.$DOMAIN/apps"
}
