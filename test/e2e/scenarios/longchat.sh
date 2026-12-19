# shellcheck shell=bash
# longchat: long and conflicting chats. bob gives todo's scout a code word,
# talks about other things for 40 turns, and asks for it back; then a
# root admin gives the scout another model in the middle of the chat
# (the provider flaky, test/e2e/flaky.sh), and it still knows the word
# and answers. Then alice and bob ask todo's coder at the same moment for
# opposite changes to the app's page (blue, green): both are answered,
# carol merges what waits for a person, and main ends with one of them,
# built and deployed, and the app is up.
# From the fixture team.
# shellcheck source=test/e2e/flaky.sh
. test/e2e/flaky.sh
section_longchat() {
talk_setup || return 0
local id code n answer right=0
echo "# a code word, 40 turns, and the word again"
code="otter$RANDOM"
id=$(chat_start bob todo/scout)
check "bob starts a chat with the scout"   test -n "$id"
id=${id:-0}
answer=$(chat_say bob "$id" "Please remember this code word for later in our chat: $code. Just say noted.")
check "it notes the word"                  test -n "$answer"
for n in $(seq 1 40); do
  answer=$(ASK_WAIT=300 chat_say bob "$id" "What is $n plus $n? Only the number. Use no tools.")
  grep -qw "$((n + n))" <<<"$answer" && right=$((right + 1))
done
check "40 more turns, nearly all right ($right)" test "$right" -ge 36
recall() { grep -qi "$code" <<<"$(ASK_WAIT=300 chat_say bob "$id" "What was the code word I asked you to remember at the start of our chat? Only the word. Use no tools.")"; }
check "it still knows the word"            recall

echo "# the scout gets another model in the middle of the chat"
flaky_setup scout
check "it still knows the word, on the other model" recall
check "and answers there"                  grep -qw 14 <<<"$(ASK_WAIT=300 chat_say bob "$id" "What is 7 plus 7? Only the number. Use no tools.")"
check "the other model answered"           grep -q "pass -> passed" "$tmp/faultllm.log"
flaky_stop

echo "# alice and bob ask the coder for opposite changes at once"
local before ca cb
before=$(last_pr app)
ca=$(chat_start alice todo/coder) cb=$(chat_start bob todo/coder)
( ASK_WAIT=1200 chat_say alice "${ca:-0}" "In todo/app, make the page's background light blue (#dbeafe), and merge it. Do not ask back." > "$tmp/long-alice.txt" ) &
local pa=$!
( ASK_WAIT=1200 chat_say bob "${cb:-0}" "In todo/app, make the page's background light green (#dcfce7), and merge it. Do not ask back." > "$tmp/long-bob.txt" ) &
local pb=$!
wait "$pa" "$pb"
check "alice is answered"                  test -s "$tmp/long-alice.txt"
check "bob is answered"                    test -s "$tmp/long-bob.txt"
for who in alice bob; do printf 'note  %s: %s\n' "$who" "$(head -c 300 "$tmp/long-$who.txt" | tr '\n' ' ')"; done
# one_colour: the page's files on main (HTML, CSS) have one of the two
# colours, not both.
one_colour() {
  local f pages=""
  for f in $(git_api "" "$hp/app/tree?ref=main" | python3 -c 'import json,sys; [print(e["path"]) for e in json.load(sys.stdin) if e["type"] == "file" and e["path"].endswith((".html", ".css"))]'); do
    pages+=$(git_api "" "$hp/app/raw/$f?ref=main")
  done
  grep -qiE '#dbeafe|#dcfce7' <<<"$pages" && ! { grep -qi '#dbeafe' <<<"$pages" && grep -qi '#dcfce7' <<<"$pages"; }
}
# What waits for a person (the human in the loop) carol approves and
# merges, oldest first; the second may no longer merge after the first.
local m
for m in $(changes_py app open 'print(" ".join(str(c["number"]) for c in sorted(cs, key=lambda c: c["number"]) if c["number"] > int(sys.argv[1])))' "$before"); do
  review app carol "$m" >/dev/null
  merges app carol "$m" carol >/dev/null || echo "note  change $m did not merge after the other"
done
check "main ends with one of them"         until_true 300 one_colour
# head_built: main's head of todo/app is what the deployer applied.
head_built() { local sha; sha=$(branch_sha "$hp/app" main) && [ -n "$sha" ] && garrison applied | grep -q "^app todo/todo@main todo.todo ${sha:0:12}"; }
check "which is built and deployed"        until_true 1200 head_built
check "the app is up"                      kubectl --namespace app-todo-todo rollout status deployment/web --timeout 300s
nothing_running() { [ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT count(*) FROM agent_traces WHERE status = 'running'" 2>/dev/null)" = 0 ]; }
check "no turn is left running"            until_true 300 nothing_running
}
