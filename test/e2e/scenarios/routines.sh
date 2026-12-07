# shellcheck shell=bash
# routines: a routine runs when main moves, with nobody watching, and asks its person.
section_routines() {
talk_setup || return 0
echo "# the developer gets a routine for when main of app moves"
cat >> "$tmp/routines.yaml" <<'YAML'
- agent: developer
  name: main-moved
  on_push: {repo: app, branch: main}
  owner: bob
  task: Call read_file on stacks/todo.yaml of the repo config of the unit todo, then say in one sentence which environments it has. Change nothing.
YAML
rpr=$(propose_config main-moved "The developer's routine" "routines.yaml=$tmp/routines.yaml")
check "carol approves the routine"         test "$(review config carol "$rpr")" = 200
check "the approval check passes"          until_true 90 approval_is "$rpr" success
check "alice merges it"                    merges config alice "$rpr" carol
# Waits until the routine has seen main, so the next push is news to it.
sleep 90
mainmoved=$(date -u +%Y-%m-%dT%H:%M:%SZ)
printf 'Notes.\n' > "$tmp/notes.md"
check "a change lands on app's main"       to_main app NOTES.md "$tmp/notes.md" "Notes"

echo "# a routine runs when main moves, with nobody watching"
# routine_post: the developer's report of its run, a post in todo's feed.
routine_post() { in_feed bob ns=todo "e['kind'] == 'post' and e['agent'] == 'todo/developer' and 'Routine main-moved, for bob' in e['detail']"; }
check "its answer is posted in todo's feed" until_true 600 routine_post
routine_post >/dev/null ||
  for s in agents gateway; do kubectl --namespace garrison logs "deployment/$s" --since=15m 2>&1 | grep -E 'main-moved|post: ' | tail -8 | sed 's/^/      /'; done
check "it read as its own account, for bob" bash -c 'kubectl --namespace garrison logs deployment/gateway --since-time="$0" 2>&1 | grep -q "mcp: bob (nobody watching, as agent-todo-developer): todo/developer: [a-z_]* \[routine todo/developer/main-moved\]"' "$mainmoved"
head_kept() { [ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT head FROM routine_state WHERE key = 'todo/developer/main-moved'")" = "$(gitea_api "" "$hp/app/branches/main" | python3 -c 'import json,sys; print(json.load(sys.stdin)["commit"]["id"])')" ]; }
check "the commit it saw is kept, for after a restart" head_kept
check "the feed has the run, for todo's people" in_feed carol ns=todo "e['kind'] == 'routine' and e['agent'] == 'todo/developer' and e['actor'] == 'bob' and e['status'] == 'ok' and e['detail'] != ''"

echo "# a routine asks its person, and goes on with the answer"
printf 'description: Asks before it decides\ntools: [list_repos]\n' > "$tmp/asker.yaml"
printf 'You ask before you decide anything, and say plainly what was decided.\n' > "$tmp/asker.md"
apr=$(REPO=$gc propose_config asker "Add the asker" "agents/asker/agent.yaml=$tmp/asker.yaml" "agents/asker/prompt.md=$tmp/asker.md")
check "a root admin approves the asker, alice merges it" lands "$apr"
cat >> "$tmp/routines.yaml" <<'YAML'
- agent: asker
  name: colour
  on_push: {repo: app, branch: main}
  owner: bob
  task: "Call ask_person with exactly this question: Which colour should the header of todo be, blue or green? Then end your turn. When you have the answer, reply with one sentence that names the colour chosen."
YAML
rpr=$(propose_config asker-routine "The asker's routine" "routines.yaml=$tmp/routines.yaml")
check "carol approves its routine in todo" test "$(review config carol "$rpr")" = 200
check "the approval check passes"          until_true 90 approval_is "$rpr" success
check "alice merges it"                    test "$(merge config alice "$rpr")" = 200
# Its routine must see main before the push, so the push is news to it.
asker_seen() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT head FROM routine_state WHERE key = 'todo/asker/colour'" | grep -q .; }
check "the routine sees main"              until_true 180 asker_seen
printf 'More notes.\n' > "$tmp/notes2.md"
check "another change lands on app's main" to_main app NOTES2.md "$tmp/notes2.md" "More notes"
# question_post: the asker's question to bob: a chat of his with it that the
# asker started, asking; prints the chat's id.
question_post() {
  api_send bob GET "/v1/chats?agent=todo/asker" >/dev/null || return 1
  local id
  for id in $(python3 -c 'import json,sys; [print(c["id"]) for c in json.load(open(sys.argv[1]))]' "$tmp/api-bob.json"); do
    api_send bob GET "/v1/chats/$id" >/dev/null
    python3 -c '
import json,sys
m = json.load(open(sys.argv[1]))["messages"]
sys.exit(0 if m and m[0]["role"] == "agent" and "Which colour" in m[0]["text"] and "Answer here" in m[0]["text"] else 1)' "$tmp/api-bob.json" && { echo "$id"; return 0; }
  done
  return 1
}
# unread: bob has a chat with the asker it wrote in, which he has not opened.
unread() { api_send bob GET "/v1/chats?agent=todo/asker" >/dev/null && grep -q '"unread":true' "$tmp/api-bob.json"; }
check "a chat of his with it is new to him"  until_true 600 unread
check "it asks bob there"                  question_post
qid=$(question_post)
# asked_in_inbox WHO: the asker's question waits in WHO's inbox (the app's,
# through the API).
asked_in_inbox() {
  api_as "$1" /v1/inbox | python3 -c '
import json,sys
sys.exit(0 if any(q.get("agent") == "todo/asker" for q in json.load(sys.stdin)["questions"]) else 1)'
}
check "bob's inbox lists it as waiting for him" until_true 60 asked_in_inbox bob
see bob /inbox "todo/asker asks bob"
check "the feed has it, waiting"           in_feed bob ns=todo "e['kind'] == 'question' and e['agent'] == 'todo/asker' and e['actor'] == 'bob' and e['status'] == 'waiting'"
check "bob answers there"                  grep -q "goes on with your answer" <<<"$(chat_say bob "${qid:-0}" "Green, please.")"
# asker_reply: what the asker said in that chat after bob's answer.
asker_reply() {
  api_send bob GET "/v1/chats/${qid:-0}" >/dev/null || return 1
  python3 -c '
import json,sys
m = json.load(open(sys.argv[1]))["messages"]
after = [x["text"] for x in m[2:] if x["role"] == "agent" and x["text"].strip()]
if not after: sys.exit(1)
print(after[0])' "$tmp/api-bob.json"
}
check "the routine goes on, and says so there" until_true 600 asker_reply
check "with bob's answer"                  grep -qi green <<<"$(asker_reply)"
check "the question is answered in the feed" in_feed bob ns=todo "e['kind'] == 'question' and e['agent'] == 'todo/asker' and e['status'] == 'ok' and 'Green' in e['detail']"
# The feed itself still lists the question; the inbox no longer offers to
# answer it (what is broken in todo may still wait there).
not_waiting() { api_as bob /v1/inbox >/dev/null && ! asked_in_inbox bob; }
check "bob's inbox no longer lists it"    until_true 60 not_waiting

echo "# another unit's routine starts on todo's releases, once todo publishes them"
# A unit site, whose sentry reports each release of todo/app. todo's
# releases reach it only once todo's publishes.yaml names site.
code=$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"username":"site","visibility":"limited","description":"Our website"}' "$api/orgs")
check "alice makes the unit site"          bash -c "[ $code = 201 ] || [ $code = 422 ]"
site_config() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/repos/site/config/raw/members.yaml?ref=main")" = 200 ]; }
check "site has its config"                until_true 120 site_config
cat > "$tmp/site-routines.yaml" <<'YAML'
- agent: sentry
  name: todo-news
  on_release: {unit: todo, repo: app}
  owner: alice
  task: In one or two sentences, say which version of the todo app was released and what it brings, from its release notes. Change nothing.
YAML
check "site gets a routine on todo's releases" set_config site routines.yaml "$tmp/site-routines.yaml"
release() { test "$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d "$(python3 -c 'import json,sys; print(json.dumps({"tag_name": sys.argv[1], "name": "Todo " + sys.argv[1], "body": sys.argv[2], "target_commitish": "main"}))' "$1" "$2")" "$hp/app/releases")" = 201; }
seen_tag() { [ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT head FROM routine_state WHERE key = 'site/sentry/todo-news'")" = "$1" ]; }
# news_runs: the finished runs of site's routine on todo's releases, as
# "status<TAB>title<TAB>detail" lines.
news_runs() { feed alice "/api/events?limit=200&ns=site" | python3 -c '
import json,sys
for e in json.load(sys.stdin):
    if e.get("kind") == "routine" and "todo/app released" in e.get("title","") and e.get("status") != "running":
        print(e["status"], e["title"], (e.get("detail") or "").replace("\n", " "), sep="\t")'; }
not_told() { ! seen_tag v0.9.0 && [ -z "$(news_runs)" ]; }
check "todo releases 0.9 of app"           release v0.9.0 "The first release."
sleep 90
check "site's routine is not told: todo publishes nothing to it" not_told
printf -- '- releases: app\n  to: [site]\n' > "$tmp/publishes.yaml"
check "todo publishes app's releases to site" set_config todo publishes.yaml "$tmp/publishes.yaml"
check "site's routine sees 0.9, and starts nothing for it" until_true 150 seen_tag v0.9.0
publishes_shown() { feed alice /u/todo.md | grep -q "the releases of app, to site"; }
check "todo's unit.md says what it publishes" publishes_shown
check "todo releases 1.0, with notes"      release v1.0.0 "Due dates for todos, and a dark mode."
news_ran() { news_runs | grep -q "^ok	.*todo/app released v1.0.0"; }
check "site's routine runs on it"          until_true 600 news_ran
from_notes() { news_runs | grep "todo/app released v1.0.0" | grep -qiE "due|dark"; }
check "it tells of the release, from its notes" from_notes
check "it ran once, on 1.0 alone"          test "$(news_runs | wc -l)" = 1
[ $failed -eq 0 ] || news_runs | sed 's/^/      /' | cut -c1-300

}
