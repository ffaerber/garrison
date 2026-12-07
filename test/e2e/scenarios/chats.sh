# shellcheck shell=bash
# chats: talking to the agents in the app (docs/status.md, The app). bob
# talks to todo's coder, privately: the agents of a unit are its
# specialists, not the commander nor the operator; the answer streams back
# and the chat keeps both messages, for bob alone. The commander, beside
# every page, answers for all of Garrison, and hands work over into bob's
# own chat with the agent, where it answers. Through the API, as the
# app's page calls it, with bob's sign-in, whose token the sign-in passes
# to the API alone. From the fixture team.
section_chats() {
echo "# chats in the app: bob talks to todo's coder"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return 0
fi
# names WHO: the names of the agents in WHO's last answer, a list.
names() { python3 -c 'import json,sys; print(" ".join(a["name"] for a in json.load(open(sys.argv[1]))))' "$tmp/api-$1.json"; }
code=$(api_send bob GET "/v1/chats/agents?unit=todo")
here=$(names bob)
check "bob may talk to todo's agents"      test "$code" = 200
check "its coder among them"               grep -qw coder <<<"$here"
check "not the commander nor the operator" bash -c '! grep -qwE "commander|operator" <<<"$0"' "$here"
code=$(api_send bob GET /v1/chats/agents)
check "the commander is for all of Garrison" grep -qw commander <<<"$(names bob)"

id=$(chat_start bob todo/coder)
check "bob starts a chat with todo's coder" test -n "$id"
answer=$(chat_say bob "${id:-0}" "Which files are in the repo todo/app? Only list them; change nothing.")
check "it answers, as it comes"            test -n "$answer"
check "naming the app's files"             grep -qiE 'main\.go|go\.mod|page\.html|Dockerfile' <<<"$answer"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"
# roles WHO: the roles of the messages in WHO's last answer, in order.
roles() { python3 -c 'import json,sys; print(" ".join(m["role"] for m in json.load(open(sys.argv[1]))["messages"]))' "$tmp/api-$1.json"; }
code=$(api_send bob GET "/v1/chats/${id:-0}")
check "the chat keeps both messages"       test "$(roles bob)" = "person agent"
see bob "/u/todo/coder?chat=${id:-0}" "Which files are in the repo todo/app?"
check "only bob's: alice cannot read it"   test "$(api_send alice GET "/v1/chats/${id:-0}")" = 404
check "nor talk in it"                     test "$(api_send alice POST "/v1/chats/${id:-0}/messages" '{"text":"hi"}')" = 404

echo "# the commander, for all of Garrison"
cid=$(chat_start bob garrison/commander)
check "bob starts a chat with the commander" test -n "$cid"
answer=$(chat_say bob "${cid:-0}" "Which apps run in my units, and are they up?")
check "it answers for todo"                grep -qi todo <<<"$answer"

echo "# a hand-over goes on in bob's own chat with the agent"
# coder_chats: how many chats bob has with todo's coder.
coder_chats() { api_send bob GET "/v1/chats?agent=todo/coder" >/dev/null; python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))))' "$tmp/api-bob.json"; }
before=$(coder_chats)
ask="Hand this over to todo's coder, so that I go on with it there: in todo/app, propose a new file NOTES.md with the line: Chats work. Call ask_agent with mode hand_over."
answer=$(chat_say bob "${cid:-0}" "$ask")
if ! grep -q "app.$DOMAIN/u/todo/coder?chat=" <<<"$answer"; then
  answer=$(chat_say bob "${cid:-0}" "Please call ask_agent now: agent todo/coder, mode hand_over, task: in todo/app, propose a new file NOTES.md with the line: Chats work.")
fi
check "it links bob's new chat with the coder" grep -q "app.$DOMAIN/u/todo/coder?chat=" <<<"$answer"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"
check "bob has one more chat with it"      test "$(coder_chats)" -gt "${before:-0}"
handed=$(grep -oE "u/todo/coder\?chat=[0-9]+" <<<"$answer" | head -n1 | sed 's/.*=//')
# answered: the handed-over chat has the coder's answer after its task.
answered() { api_send bob GET "/v1/chats/${handed:-0}" >/dev/null && [ "$(roles bob)" = "person agent" ]; }
check "where the coder answers"            until_true 900 answered
first() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["messages"][0]["text"])' "$tmp/api-bob.json"; }
check "after the task it was handed"       grep -q "^Handed over by garrison/commander" <<<"$(first)"
}
