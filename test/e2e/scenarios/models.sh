# The agents' models of a test run, chosen as a root admin does after the
# setup: on the Models page in the app, alice chooses which agents use which
# model, of the providers the setup added (PROVIDERS in .env), in one change.
# AGENT_MODELS (from test/vm/steps.sh, out of .env) names them, e.g.
# "coder=ollama-cloud/glm-5.3". Without it, every agent keeps the default.

# choice DEFAULT AGENT=MODEL...: the Models page's choice, as JSON.
choice() { python3 -c 'import json,sys; print(json.dumps({"default": sys.argv[1], "agents": dict(a.split("=", 1) for a in sys.argv[2:])}))' "$@"; }

section_models() {
  [ -n "${AGENT_MODELS:-}" ] || { echo "skip  no AGENT_MODELS: every agent keeps the default model"; return 0; }
  local cfg=$api/repos/garrison/config pr pair agent model fields=() provider
  llm() { gitea_api "" "$cfg/raw/llm/$1?ref=main"; }
  check "alice signs in" until_true 60 home_login alice
  for pair in $AGENT_MODELS; do
    provider=${pair#*=}; provider=${provider%%/*}
    check "the setup added $provider" grep -q "^  $provider:" <<<"$(llm providers.yaml)"
  done
  for pair in $AGENT_MODELS; do
    agent=${pair%%=*} model=${pair#*=}
    listed() { llm models.yaml | grep -qF "\"$1\": {"; }
    check "the model sync lists $model on main by itself" until_true 300 listed "$model"
    fields+=("$agent=$model")
  done
  # shellcheck disable=SC2046
  check "the Models page offers them" python3 -c '
import json,sys
offered = sum(json.loads(sys.argv[1])["offered"].values(), [])
sys.exit(0 if all(m in offered for m in sys.argv[2:]) else 1)' "$(api_as alice /v1/models)" $(for p in $AGENT_MODELS; do echo "${p#*=}"; done)
  api_send alice POST /v1/models/choice "$(choice "$(llm providers.yaml | sed -n 's/^default: *"\{0,1\}\([^"]*\)"\{0,1\}.*/\1/p')" "${fields[@]}")" >/dev/null
  pr=$(api_answer alice change)
  check "alice chooses them in one change" test -n "$pr"
  # lands: the install's admin approves, alice merges once the check passes.
  check "the install's admin approves it, alice merges it" lands "${pr:-0}"
  for pair in $AGENT_MODELS; do
    agent=${pair%%=*} model=${pair#*=}
    check "$agent uses $model" grep -qF "model: \"$model\"" <<<"$(gitea_api "" "$cfg/raw/agents/$agent/agent.yaml?ref=main")"
    check "which is turned on" grep -qF "\"$model\": {enabled: true" <<<"$(llm models.yaml)"
  done
}
