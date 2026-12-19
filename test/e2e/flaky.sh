# shellcheck shell=bash
# The provider flaky, for the scenarios faults and late: test/e2e/faultllm.py
# on this machine, in front of the real default provider, breaking on
# command. Sourced by their scenario files.

flaky_modefile=/tmp/faultllm.mode
# flaky WORDS: what the provider does from the next request on (faultllm.py:
# pass, error N, down, stall S, cut N).
flaky() { echo "$*" > $flaky_modefile; }

# flaky_setup AGENT: starts the provider flaky and gives it to AGENT (one
# of garrison/config, e.g. scout): alice adds it on the Models page, a
# root admin approves, the model sync lists its model, alice chooses it
# for AGENT. Its log is $tmp/faultllm.log; flaky_stop ends it.
flaky_setup() {
  local agent=$1 gc_api=$api/repos/garrison/config ip prov upstream model keyfile code pr
  echo "# a provider that breaks on command, for the $agent"
  _llm() { git_api "" "$gc_api/raw/llm/$1?ref=main"; }
  model=$(_llm providers.yaml | python3 -c 'import sys,yaml; print(yaml.safe_load(sys.stdin)["default"])')
  prov=${model%%/*} model=${model#*/}
  upstream=$(_llm providers.yaml | python3 -c 'import sys,yaml; print(yaml.safe_load(sys.stdin)["providers"][sys.argv[1]]["url"])' "$prov")
  keyfile=$ETC/llm-keys/$prov
  [ -s "$keyfile" ] || keyfile=$ETC/llm-api-key
  ip=$(hostname -I | awk '{print $1}')
  flaky pass
  python3 test/e2e/faultllm.py "$upstream" "$keyfile" 11500 $flaky_modefile > "$tmp/faultllm.log" 2>&1 &
  flaky_pid=$!
  _listed() { web --max-time 30 "http://$ip:11500/v1/models" | grep -qF "\"$model\""; }
  check "it passes the real provider's models on" until_true 30 _listed
  code=$(api_send alice POST /v1/models/providers "$(python3 -c 'import json,sys; print(json.dumps({"name": "flaky", "url": sys.argv[1], "key": "fault-test", "include": [sys.argv[2]]}))' "http://$ip:11500/v1" "$model")")
  pr=$(api_answer alice change)
  check "alice adds it as the provider flaky" test -n "$pr"
  [ -n "$pr" ] || printf 'note  status %s: %s\n' "$code" "$(head -c 300 "$tmp/api-alice.json")"
  check "it lands" lands "${pr:-0}"
  _synced() { _llm models.yaml | grep -qF "\"flaky/$model\": {"; }
  check "the model sync lists flaky/$model" until_true 600 _synced
  api_send alice POST /v1/models/choice "$(python3 -c 'import json,sys; print(json.dumps({"default": sys.argv[1], "agents": {sys.argv[3]: sys.argv[2]}}))' "$prov/$model" "flaky/$model" "$agent")" >/dev/null
  pr=$(api_answer alice change)
  check "alice gives it to the $agent" test -n "$pr"
  check "that lands too" lands "${pr:-0}"
  check "the $agent uses it" grep -qF "model: \"flaky/$model\"" <<<"$(git_api "" "$gc_api/raw/agents/$agent/agent.yaml?ref=main")"
  # The agent service reads the model files again after a minute.
  sleep 70
}

# flaky_stop: ends the provider and shows what it saw.
flaky_stop() {
  kill "$flaky_pid" 2>/dev/null
  echo "# what the provider saw"
  cut -c1-120 "$tmp/faultllm.log" | tail -n 40 | sed 's/^/      /'
}
