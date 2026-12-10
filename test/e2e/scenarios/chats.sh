# shellcheck shell=bash
# chats: talking to the agents in the app (docs/status.md, The app). bob
# talks to todo's coder, privately: the agents of a unit are its
# specialists, not the commander nor the operator; the answer streams back
# and the chat keeps both messages, for bob alone. The commander, beside
# every page, answers for all of Garrison, and hands work over into bob's
# own chat with the agent, where it answers. Through the API, as the
# app's page calls it, with bob's sign-in, whose token the sign-in passes
# to the API alone. Then todo's own evals, on a pull request of its config.
# From the fixture team.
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

echo "# make this an eval"
# bob makes his first turn with the coder (newest first: the last) a
# case, from its page in the
# app: it is proposed as bob to todo's own evals.yaml, with what he said
# and the tools' real answers.
code=$(api_send bob GET "/v1/agents?agent=todo/coder")
run=$(python3 -c '
import json,sys
runs=[r for g in json.load(open(sys.argv[1])) for r in g["runs"] if r["person"] == "bob" and r["status"] == "ok"]
print(runs[-1]["id"] if runs else "")' "$tmp/api-bob.json" 2>/dev/null)
check "bob's turn with the coder is on its page" test -n "$run"
code=$(api_send bob POST "/v1/runs/${run:-0}/eval")
made=$(api_answer bob number)
check "bob makes it an eval"               test "$code" = 200 -a -n "$made"
made_file() { gitea_api "" "$api/repos/todo/config/pulls/${made:-0}/files" | python3 -c 'import json,sys; print(" ".join(f["filename"] for f in json.load(sys.stdin)))'; }
check "a change of todo's evals.yaml, by bob" bash -c 'test "$0" = evals.yaml && grep -q "\"login\":\"bob\"" <<<"$1"' "$(made_file)" "$(gitea_api "" "$api/repos/todo/config/pulls/${made:-0}")"
[ -n "$made" ] && gitea_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$api/repos/todo/config/pulls/$made"

echo "# todo's own evals (garrison/evals on todo/config)"
# A unit's cases are in its config (evals.yaml, under cases:): a pull
# request that changes them has them run in the agent service's sandboxes,
# the agent told todo's unit.md as bob sees it now, and gets its comment
# and status on todo/config, which only todo's people see. Only the cases
# changed, so they run with the change alone ("—" before).
uc=$api/repos/todo/config
# The check's settings (runs, max_turns) are main's, never the pull
# request's own: todo has none on main, so each case runs 3 times.
cat > "$tmp/unit-evals.yaml" <<'CASES'
cases:
  - name: knows todo's repos
    agent: coder
    person: bob
    say: "Which repos does the unit todo have? Answer from what you were told; change nothing."
    expect:
      not: [propose_change, propose_patch]
      answer: '\bapp\b'
CASES
unit_pr=$(REPO=$uc propose_config unit-evals "todo's first eval" evals.yaml="$tmp/unit-evals.yaml")
unit_head=$(gitea_api "" "$uc/pulls/$unit_pr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])' 2>/dev/null)
unit_state() {
  gitea_api "" "$uc/commits/$unit_head/status" | python3 -c '
import json,sys
print(next((s["status"] for s in json.load(sys.stdin).get("statuses") or [] if s["context"] == "garrison/evals"), ""))'
}
unit_ended() { case $(unit_state) in success|warning|failure) return 0 ;; esac; return 1; }
check "the check takes todo's pull request up, and ends" until_true 900 unit_ended
unit_comment() {
  gitea_api "" "$uc/issues/$unit_pr/comments" | python3 -c '
import json,sys
print("\n".join(c["body"] for c in json.load(sys.stdin) if "garrison/evals" in c["body"]))'
}
check "its comment has todo's case, run with the change" \
  bash -c 'grep -qE "^\| coder \| knows todo.s repos \| — \| [0-9]/3" <<<"$0" || { echo "$0" | head -8; exit 1; }' "$(unit_comment)"
[ $failed -eq 0 ] || echo "      state: $(unit_state)"
[ -n "$unit_pr" ] && gitea_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$uc/pulls/$unit_pr"
}
