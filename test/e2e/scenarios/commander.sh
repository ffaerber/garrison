# shellcheck shell=bash
# commander: the commander finds the agent; the operator guides, asking what it cannot know.
section_commander() {
talk_setup || return 0
echo "# bob asks the commander, beside every page, which finds the agent for him"
answer=$(ask_agent todo bob "Which agent should I talk to for screenshots of the todo app for its homepage? Only tell me whom; do not do it yourself." commander)
if ! grep -qiE "sentry|marketing" <<<"$answer"; then
  printf 'retry it named no agent for screenshots; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent todo bob "Please call find_agents and tell me which agent makes screenshots." commander)
fi
check "it names an agent for screenshots"  grep -qiE "sentry|marketing" <<<"$answer"
# In the same chat, a follow-up question gets another answer.
answer=$(ask_agent todo bob "And which one looks things up on the web? Only the name." commander)
check "a follow-up in its chat gets another answer" grep -qi scout <<<"$answer"
# It is Garrison's, for all of it: it hands work to the agents as they work
# in todo.
handed() { in_feed bob ns=todo "e['kind'] == 'ask' and e['started_by'] == 'agent garrison/commander' and e['actor'] == 'bob' and e['agent'].startswith('todo/')" >/dev/null; }
# While it works, the dashboard lists it: bob's, as it works for him.
# working WHO AGENT: the dashboard's /api/running, as WHO, lists AGENT at
# work for WHO.
working() {
  feed "$1" /api/running | python3 -c '
import json,sys
v = json.load(sys.stdin)
sys.exit(0 if any(a["agent"] == sys.argv[1] and a["for"] == sys.argv[2] for a in v["agents"]) else 1)' "$2" "$1"
}
idle() { ! working bob commander; }
ask_agent todo bob "Hand this to the agent that knows the stacks: which stacks does the unit todo have? Have it answer here." commander >"$tmp/handoff" &
asking=$!
check "while it works, bob's dashboard lists it" until_true 120 working bob commander
check "and the app's header counts it"     python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["total"] >= 1 else 1)' <<<"$(api_as bob /v1/running)"
wait "$asking"
answer=$(cat "$tmp/handoff")
check "once it has answered, it is gone"   until_true 60 idle
if ! handed; then
  printf 'retry it handed nothing over; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent todo bob "Please use ask_agent now: ask the operator which stacks the unit todo has." commander)
fi
check "it hands a task over, as the feed shows" handed
check "which the agent finishes"           in_feed_soon bob ns=todo 300 "e['kind'] == 'ask' and e['started_by'] == 'agent garrison/commander' and e['status'] == 'ok'"

echo "# the operator guides: it asks for what it cannot know, then does it"
# orgs: the names of every unit.
orgs() { gitea_api "" "$api/admin/orgs?limit=50" | python3 -c 'import json,sys; print(" ".join(sorted(o["username"] for o in json.load(sys.stdin))))'; }
before=$(orgs)
answer=$(ask_agent garrison alice "Please create an organization for me.")
check "asked for an organisation, it makes none" test "$(orgs)" = "$before"
check "and asks for its name"              grep -Eqi '\?|tell me|what name|the name|a name|its name|name for' <<<"$answer"
printf 'it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
asked_back=$answer
# It may also ask what the unit is for: the answer says both.
answer=$(ask_agent garrison alice "Call it family. It is for our family's apps and photos.")
family_made() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/orgs/family")" = 200 ]; }
check "told the name, it makes the unit family, as alice" until_true 30 family_made
# The prompt says to call it a unit; the local model does so in its
# question or once it made it, so either answer counts.
check "it names it a unit"            grep -qi 'unit' <<<"$asked_back $answer"

since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
# routines.yaml may not exist yet: Gitea's 404 is JSON, not a list.
routines_before=$(gitea_api "" "$hp/config/raw/routines.yaml" | python3 -c 'import sys,yaml; d = yaml.safe_load(sys.stdin); print(len(d) if isinstance(d, list) else 0)')
answer=$(ask_agent todo alice "Please create me a cron job: every day at 9 o'clock in the morning, check that the todo app answers on main and tell us. Do not ask back.")
# routine_pr: the open pull request of todo/config by alice that changes routines.yaml.
routine_pr() {
  local n
  for n in $(gitea_api "" "$hp/config/pulls?state=open&limit=10" | python3 -c 'import json,sys; [print(p["number"]) for p in json.load(sys.stdin) if p["user"]["login"]=="alice"]' 2>/dev/null); do
    gitea_api "" "$hp/config/pulls/$n/files" | grep -q '"filename":"routines.yaml"' && { echo "$n"; return 0; }
  done
  return 1
}
if ! routine_pr >/dev/null; then
  printf 'retry the operator proposed no routine; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent todo alice "Please go ahead now: propose the routine in todo with add_routine.")
fi
check "it proposes it with add_routine, as alice" grep -Eq "mcp: alice: .*add_routine" <<<"$(mcp_calls "$since" alice)"
cpr=$(routine_pr)
check "it proposes a routine in todo's config, as alice" test -n "$cpr"
gitea_api "" "$hp/config/raw/routines.yaml?ref=$(gitea_api "" "$hp/config/pulls/${cpr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])' 2>/dev/null)" > "$tmp/cron.yaml"
check "daily at 9, owned by alice, by one of garrison's agents" python3 -c '
import sys,yaml
r = yaml.safe_load(open(sys.argv[1])) or []
sys.exit(0 if any(str(x.get("schedule","")).split()[:2] == ["0","9"] and x.get("owner") == "alice" and x.get("agent") in ("operator","commander","sentry","scout","coder","media","marketing") for x in r) else 1)' "$tmp/cron.yaml"
check "keeping the routines there"         python3 -c 'import sys,yaml; sys.exit(0 if len(yaml.safe_load(open(sys.argv[1])) or []) == int(sys.argv[2]) + 1 else 1)' "$tmp/cron.yaml" "${routines_before:-0}"
cron_ok() {
  gitea_api "" "$hp/config/commits/$(gitea_api "" "$hp/config/pulls/${cpr:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])')/status" | python3 -c '
import json,sys
sys.exit(0 if any(s["context"] == "garrison/approval" and s["status"] == "success" for s in json.load(sys.stdin).get("statuses") or []) else 1)'
}
check "carol approves it"                  test "$(gitea_api carol -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"event":"APPROVED","body":"Good."}' "$hp/config/pulls/${cpr:-0}/reviews")" = 200
check "the approval check passes"          until_true 120 cron_ok
gitea_api alice -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$hp/config/pulls/${cpr:-0}"

echo "# something new: it asks which unit it belongs in"
# The commander has no unit's context: a news page on freeze dryers fits
# none of bob's units (todo is "Our todo list"), so it asks where it goes
# (research, a new unit, or one of his all the same) and hands nothing over
# yet (prompt.md).
repos() { gitea_api "" "$api/orgs/todo/repos?limit=50" | python3 -c 'import json,sys; print(" ".join(sorted(r["name"] for r in json.load(sys.stdin))))'; }
todo_repos=$(repos)
# The newest handover of the commander's in todo so far: in_feed prints the newest match.
last_handed=$(in_feed bob ns=todo "e['kind'] == 'ask' and e['started_by'] == 'agent garrison/commander'" || echo 0)
rm -f "$tmp/talk-bob-garrison-commander"   # a new chat
answer=$(ask_agent garrison bob "Make me a news page that follows what is new about freeze dryers." commander)
printf 'it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"
check "it asks where it belongs"           grep -Eqi '\?' <<<"$answer"
check "naming a unit of its own or research" grep -Eqi 'new unit|own unit|unit of its own|research|another unit|separate unit|todo|family' <<<"$answer"
check "and makes nothing in todo"          test "$(repos)" = "$todo_repos"
nothing_handed() { ! in_feed bob ns=todo "e['kind'] == 'ask' and e['status'] == 'running' and e['started_by'] == 'agent garrison/commander' and e['id'] > $last_handed" >/dev/null; }
check "nor hands it to an agent there yet" nothing_handed

echo "# \"my units\": all of bob's units, without asking back"
# bob is in todo and family by now: a question that only looks needs no
# choice, so the commander answers for each (from unit.md, or asking the
# agents), and asks neither which unit nor leave to look.
rm -f "$tmp/talk-bob-garrison-commander"   # a new chat
answer=$(ask_agent garrison bob "Which apps run in my units, and are they healthy?" commander)
check "it answers for todo, and whether its app runs" bash -c 'grep -qi "todo" <<<"$0" && grep -qiE "running|healthy|up|ready" <<<"$0"' "$answer"
check "without asking which unit, or leave to look" bash -c '! grep -qiE "which unit|which one|want me to|shall i|should i ask|or all" <<<"$0"' "$answer"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"

echo "# next steps as buttons: the commander's own"
# Something left to do: the commander offers it with suggest, and the app
# shows those steps (suggest's whole requests) as buttons under its answer.
# A retry with a plainer request, as models differ in when they offer steps.
offered() { grep -qiE "coder" <<<"$1" && ! grep -qiE "^(sure|yes|ok)\b" <<<"$1"; }
rm -f "$tmp/talk-bob-garrison-commander"
ask_agent garrison bob "The todo app's page background should be light green instead of white. Do not change anything yet: tell me which agent would make that change, and offer it as a next step." commander >/dev/null
steps=$(chat_next bob)
if ! offered "$steps"; then
  rm -f "$tmp/talk-bob-garrison-commander"
  ask_agent garrison bob "Do not change anything. Call the tool suggest with one next step: have @coder make the background of the todo app light green." commander >/dev/null
  steps=$(chat_next bob)
fi
check "its next steps are offered, for @coder" offered "$steps"
check "each a whole request"                  bash -c 'while read -r l; do [ ${#l} -ge 8 ] || exit 1; done <<<"$0"' "$steps"
[ $failed -eq 0 ] || printf 'note  next steps: %s\n' "$(tr '\n' '|' <<<"$steps")"
}
