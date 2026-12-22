# shellcheck shell=bash
# late: answers that come after the asker stopped waiting. The commander's
# turns are made short (four minutes) and the scout slow (test/e2e/flaky.sh:
# each of its LLM requests waits 150 s), so the commander stops waiting
# for the scout it asked and tells bob so; the scout's answer comes into
# bob's chat with the commander once it is done. Then the same, with the
# agent service restarting while the scout still works: bob is told in
# that chat, the answer or that it was cut off, never nothing. From the
# fixture team.
# shellcheck source=test/e2e/flaky.sh
. test/e2e/flaky.sh
section_late() {
talk_setup || return 0
flaky_setup scout
echo "# the commander's turns are short: four minutes"
git_api "" "$gc/raw/agents/commander/agent.yaml?ref=main" | grep -v '^turn:' > "$tmp/commander.yaml"
echo "turn: 4m" >> "$tmp/commander.yaml"
local pr
pr=$(REPO=$gc propose_config short-commander "The commander's turns are short" "agents/commander/agent.yaml=$tmp/commander.yaml")
check "alice proposes it, a root admin approves, it lands" lands "${pr:-0}"
# The agent service reads the agents again after a minute.
sleep 70

# psql SQL: one value from the events database.
psql() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "$1" 2>/dev/null; }
scout_busy() { [ "$(psql "SELECT count(*) FROM agent_traces WHERE agent = 'todo/scout' AND status = 'running'")" != 0 ]; }
scout_done() { ! scout_busy; }
# agent_said ID TEXT: an agent's message in bob's chat ID has TEXT.
agent_said() {
  api_send bob GET "/v1/chats/$1" >/dev/null && python3 -c '
import json,sys
m=json.load(open(sys.argv[1]))["messages"]
sys.exit(0 if any(x["role"] == "agent" and sys.argv[2].lower() in x["text"].lower() for x in m) else 1)' "$tmp/api-bob.json" "$2"
}
idle() { api_send bob GET "/v1/chats/$1" >/dev/null && python3 -c 'import json,sys; sys.exit(1 if json.load(open(sys.argv[1]))["chat"]["working"] else 0)' "$tmp/api-bob.json"; }
# ask_scout W: the question for the commander.
# not_given WORD ANSWER: no sentence of ANSWER gives WORD as the scout's
# answer. Repeating the request ("I asked the scout to say only the word
# WORD") is no answer: a sentence naming the asking does not count.
not_given() {
  python3 - "$@" <<'PY'
import re, sys
w, answer = sys.argv[1].lower(), sys.argv[2].lower()
for s in re.split(r"(?<=[.!?\n])\s*", answer):
    if w in s and not re.search(r"\b(ask|asked|asking|request|requested)\b|\bto say\b", s):
        print("gives it:", s.strip()); sys.exit(1)
PY
}
ask_scout() { echo "In the unit todo, ask todo's scout with ask_agent (mode ask, not a hand-over) to say only the word $1, and tell me the word it said."; }

echo "# the scout answers after the commander stopped waiting"
local cid w answer t0
cid=$(chat_start bob garrison/commander)
check "bob starts a chat with the commander" test -n "$cid"
cid=${cid:-0}
w=late$RANDOM$RANDOM
flaky stall 150
t0=$SECONDS
answer=$(ASK_WAIT=600 chat_say bob "$cid" "$(ask_scout "$w")")
check "the commander answers within its turn" test -n "$answer" -a $((SECONDS - t0)) -lt 300
check "saying the scout still works on it"  grep -qiE "still|later|once it|when it|as soon as|will (come|post|arrive|land|follow)|not (yet|done)|n[o'’]t (answered|replied|finished|come back)" <<<"$answer"
check "not making up the word"              not_given "$w" "$answer"
printf 'note  %ds; it said: %s\n' $((SECONDS - t0)) "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
check "his chat is not left busy"           until_true 60 idle "$cid"
check "the scout's word comes into his chat later" until_true 900 agent_said "$cid" "$w"
check "the scout's turn ended"              until_true 120 scout_done
# The commander is woken with it: a turn of its own after the scout's
# message, though bob said nothing.
goes_on() {
  api_send bob GET "/v1/chats/$1" >/dev/null && python3 -c '
import json,sys
m=json.load(open(sys.argv[1]))["messages"]
at=[i for i,x in enumerate(m) if x["role"] == "agent" and "which garrison/commander asked for bob, is done" in x["text"]]
after=m[at[-1]+1:] if at else []
sys.exit(0 if after and all(x["role"] == "agent" for x in after) else 1)' "$tmp/api-bob.json"
}
check "and the commander goes on with it by itself" until_true 300 goes_on "$cid"
check "then his chat is free again"         until_true 120 idle "$cid"

echo "# the agent service restarts while the scout still works"
w=late$RANDOM$RANDOM
answer=$(ASK_WAIT=600 chat_say bob "$cid" "$(ask_scout "$w")")
check "the commander answers that it waits" grep -qiE "still|later|once it|when it|as soon as|will (come|post|arrive|land|follow)|not (yet|done)|n[o'’]t (answered|replied|finished|come back)" <<<"$answer"
check "while the scout still works"         until_true 60 scout_busy
check "the agent service restarts"          bash -c 'kubectl --namespace garrison rollout restart deployment/agents >/dev/null && kubectl --namespace garrison rollout status deployment/agents --timeout 300s >/dev/null'
flaky pass
told() { agent_said "$cid" "$w" || agent_said "$cid" "cut off"; }
check "bob is told in his chat: the word, or that the scout was cut off" until_true 600 told
check "no turn of the scout is left running" until_true 300 scout_done
check "his chat is not left busy"           until_true 60 idle "$cid"
w=late$RANDOM$RANDOM
check "asked again, the scout's word comes" grep -qi "$w" <<<"$(ASK_WAIT=900 chat_say bob "$cid" "$(ask_scout "$w")")"
flaky_stop
}
