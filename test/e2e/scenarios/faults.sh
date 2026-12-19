# shellcheck shell=bash
# faults: the agents' talk when what it needs breaks partway. todo's scout
# is given a provider that breaks on command (test/e2e/faultllm.py, in
# front of the real one): errors for a moment, down for good, a stream cut
# off, a slow answer. Its sandbox, Postgres and the agent service go away
# in the middle of a turn, and of a hand-off from the commander. Each
# time bob gets an answer or a plain error, within minutes, no turn is
# left running, his chat is not left busy, and the next question works.
# From the fixture team.
section_faults() {
talk_setup || return 0
local gc_api=$api/repos/garrison/config ip prov upstream model keyfile modefile=/tmp/faultllm.mode
echo "# a provider that breaks on command"
llm() { git_api "" "$gc_api/raw/llm/$1?ref=main"; }
model=$(llm providers.yaml | python3 -c 'import sys,yaml; print(yaml.safe_load(sys.stdin)["default"])')
prov=${model%%/*} model=${model#*/}
upstream=$(llm providers.yaml | python3 -c 'import sys,yaml; print(yaml.safe_load(sys.stdin)["providers"][sys.argv[1]]["url"])' "$prov")
keyfile=$ETC/llm-keys/$prov
[ -s "$keyfile" ] || keyfile=$ETC/llm-api-key
ip=$(hostname -I | awk '{print $1}')
echo pass > $modefile
python3 test/e2e/faultllm.py "$upstream" "$keyfile" 11500 $modefile > "$tmp/faultllm.log" 2>&1 &
local fault_pid=$!
# mode WORDS: what the provider does from the next request on.
mode() { echo "$*" > $modefile; }
models_listed() { web --max-time 30 "http://$ip:11500/v1/models" | grep -qF "\"$model\""; }
check "it passes the real provider's models on" until_true 30 models_listed
code=$(api_send alice POST /v1/models/providers "$(python3 -c 'import json,sys; print(json.dumps({"name": "flaky", "url": sys.argv[1], "key": "fault-test", "include": [sys.argv[2]]}))' "http://$ip:11500/v1" "$model")")
pr=$(api_answer alice change)
check "alice adds it as the provider flaky" test -n "$pr"
[ -n "$pr" ] || printf 'note  status %s: %s\n' "$code" "$(head -c 300 "$tmp/api-alice.json")"
check "it lands" lands "${pr:-0}"
synced() { llm models.yaml | grep -qF "\"flaky/$model\": {"; }
check "the model sync lists flaky/$model" until_true 600 synced
api_send alice POST /v1/models/choice "$(python3 -c 'import json,sys; print(json.dumps({"default": sys.argv[1], "agents": {"scout": sys.argv[2]}}))' "$prov/$model" "flaky/$model")" >/dev/null
pr=$(api_answer alice change)
check "alice gives it to the scout" test -n "$pr"
check "that lands too" lands "${pr:-0}"
check "the scout uses it" grep -qF "model: \"flaky/$model\"" <<<"$(git_api "" "$gc_api/raw/agents/scout/agent.yaml?ref=main")"
# The agent service reads the model files again after a minute.
sleep 70

# psql SQL: one value from the events database.
psql() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "$1" 2>/dev/null; }
# running AGENT: how many turns of AGENT are still running.
running() { psql "SELECT count(*) FROM agent_traces WHERE agent = '$1' AND status = 'running'"; }
none_running() { [ "$(running "$1")" = 0 ]; }
scout_busy() { [ "$(running todo/scout)" != 0 ]; }
# nothing_running: no turn of the scout's nor the commander's runs.
nothing_running() { none_running todo/scout && none_running garrison/commander; }
# idle ID: bob's chat ID is not busy, as the app shows it.
idle() { api_send bob GET "/v1/chats/$1" >/dev/null && python3 -c 'import json,sys; sys.exit(1 if json.load(open(sys.argv[1]))["chat"]["working"] else 0)' "$tmp/api-bob.json"; }
# said ID TEXT: the last message of bob's chat ID is the agent's, with TEXT.
said() {
  api_send bob GET "/v1/chats/$1" >/dev/null && python3 -c '
import json,sys
m=json.load(open(sys.argv[1]))["messages"]
sys.exit(0 if m and m[-1]["role"] == "agent" and sys.argv[2].lower() in m[-1]["text"].lower() else 1)' "$tmp/api-bob.json" "$2"
}
pelican="Say only the word pelican, nothing else. Use no tools."
# asked ID: bob asks in chat ID for the word, and the scout says it.
asked() { grep -qi pelican <<<"$(ASK_WAIT=600 chat_say bob "$1" "$pelican")"; }
# plain FILE: the done event's text in FILE says it stopped, and why.
plain() { grep -qiE 'stopped|error|unavailable|down|could not|cannot|fail' <<<"$(chat_done "$1")"; }
# in_background ID TEXT: bob asks TEXT in chat ID, without waiting; the
# stream goes to $tmp/bg.sse, its end status to $tmp/bg.code.
in_background() {
  ( code=$(api_as bob "/v1/chats/$1/messages" --max-time 900 -o "$tmp/bg.sse" -w '%{http_code}' -X POST \
      -H "Origin: https://app.$DOMAIN" -H 'Content-Type: application/json' --data-binary "$(json_obj text="$2")")
    echo "$code" > "$tmp/bg.code" ) &
  bg_pid=$!
}
# ended: the background question's stream has ended (or curl gave up).
ended() { ! kill -0 "$bg_pid" 2>/dev/null; }
local id bg_pid t0
id=$(chat_start bob todo/scout)
check "bob starts a chat with todo's scout" test -n "$id"
id=${id:-0}
check "it answers while the provider is well" asked "$id"

echo "# a short outage: two errors, then well again"
mode error 2
check "the scout still answers"            asked "$id"
check "the provider was asked again"       grep -q "error 1 -> 500" "$tmp/faultllm.log"

echo "# the provider is down"
mode down
t0=$SECONDS
answer=$(ASK_WAIT=600 chat_say bob "$id" "$pelican")
check "bob gets an answer"                 test -n "$answer"
check "which says it stopped, and why"     plain "$tmp/chat-bob.sse"
check "within 5 minutes"                   test $((SECONDS - t0)) -lt 300
printf 'note  %ds; it said: %s\n' $((SECONDS - t0)) "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
check "no turn of the scout is left running" until_true 60 none_running todo/scout
check "his chat is not left busy"          idle "$id"
mode pass
check "once it is back, the next question works" asked "$id"

echo "# the stream breaks off in the middle"
mode cut 1
t0=$SECONDS
answer=$(ASK_WAIT=600 chat_say bob "$id" "$pelican")
check "bob gets an answer"                 test -n "$answer"
check "the word, or why it stopped"        bash -c 'grep -qi pelican <<<"$0" || grep -qiE "stopped|error|broke|fail" <<<"$0"' "$answer"
check "within 5 minutes"                   test $((SECONDS - t0)) -lt 300
check "the stream was cut"                 grep -q "cut .* broke off" "$tmp/faultllm.log"
mode pass
check "the next question works"            asked "$id"

echo "# a slow provider: 45 s before each answer begins"
mode stall 45
check "the scout waits for it, and answers" asked "$id"
mode pass

echo "# the sandbox goes away in the middle of a turn"
mode stall 60
in_background "$id" "$pelican"
sandbox() { sandbox_of todo/scout "app:$id"; }
has_sandbox() { [ -n "$(sandbox)" ]; }
check "the scout works on it"              until_true 120 has_sandbox
check "in a turn"                          until_true 60 scout_busy
sb=$(sandbox)
kubectl --namespace garrison-sandboxes delete pod "$sb" --wait=false >/dev/null 2>&1
mode pass
check "bob's question ends"                until_true 600 ended
check "with an answer"                     chat_done "$tmp/bg.sse"
printf 'note  it said: %s\n' "$(chat_done "$tmp/bg.sse" | head -c 300 | tr '\n' ' ')"
check "no turn of the scout is left running" until_true 120 none_running todo/scout
check "his chat is not left busy"          until_true 60 idle "$id"
check "the next question works"            asked "$id"

echo "# Postgres restarts in the middle of a turn"
mode stall 60
in_background "$id" "$pelican"
check "the scout works on it"              until_true 120 scout_busy
kubectl --namespace garrison rollout restart deployment/postgres >/dev/null
check "Postgres is back"                   kubectl --namespace garrison rollout status deployment/postgres --timeout 300s
mode pass
check "bob's question ends"                until_true 600 ended
printf 'note  status %s; it said: %s\n' "$(cat "$tmp/bg.code" 2>/dev/null)" "$(chat_done "$tmp/bg.sse" 2>/dev/null | head -c 300 | tr '\n' ' ')"
check "no turn of the scout is left running" until_true 300 none_running todo/scout
check "his chat is not left busy"          until_true 300 idle "$id"
check "the next question works"            asked "$id"

echo "# a hand-off from the commander to the scout, which is down"
local cid
cid=$(chat_start bob garrison/commander)
check "bob starts a chat with the commander" test -n "$cid"
cid=${cid:-0}
handoff="In the unit todo, ask todo's scout with ask_agent (mode ask, not a hand-over) to say the word pelican, and tell me what it answered, or that it could not."
mode down
t0=$SECONDS
answer=$(ASK_WAIT=900 chat_say bob "$cid" "$handoff")
check "bob gets the commander's answer"    test -n "$answer"
check "within 10 minutes"                  test $((SECONDS - t0)) -lt 600
asked_scout() { [ "$(psql "SELECT count(*) FROM agent_traces t JOIN agent_traces up ON up.id = t.parent WHERE t.agent = 'todo/scout' AND up.agent = 'garrison/commander' AND t.at > now() - interval '20 minutes'")" != 0 ]; }
check "it asked the scout"                 asked_scout
check "it does not make up the scout's word" bash -c '! grep -qi pelican <<<"$0" || grep -qiE "could not|couldn.t|unable|fail|error|down|did not|didn.t|no answer" <<<"$0"' "$answer"
printf 'note  %ds; it said: %s\n' $((SECONDS - t0)) "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
check "no turn is left running"            until_true 120 nothing_running
mode pass
check "once it is back, the hand-off works" grep -qi pelican <<<"$(ASK_WAIT=900 chat_say bob "$cid" "$handoff")"

echo "# the agent service restarts during a hand-off"
mode stall 90
in_background "$cid" "$handoff"
check "the scout works on it"              until_true 300 scout_busy
check "the agent service restarts"         bash -c 'kubectl --namespace garrison rollout restart deployment/agents >/dev/null && kubectl --namespace garrison rollout status deployment/agents --timeout 300s >/dev/null'
mode pass
check "bob's question ends"                until_true 300 ended
check "he is told in his chat that it was cut off" until_true 300 said "$cid" "cut off"
check "no turn is left running"            until_true 300 nothing_running
check "his chat is not left busy"          until_true 120 idle "$cid"
check "asked again, it works"              grep -qi pelican <<<"$(ASK_WAIT=900 chat_say bob "$cid" "$handoff")"

kill "$fault_pid" 2>/dev/null
echo "# what the provider saw"
cut -c1-120 "$tmp/faultllm.log" | tail -n 40 | sed 's/^/      /'
}
