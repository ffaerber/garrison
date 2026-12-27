# shellcheck shell=bash
# agents: the agents answer people in their chats in the app and propose
# through the gateway's MCP tools, with the rights of the person who asks. They talk to the real
# LLM, so answers vary; the checks look at what the agents did (tools called,
# changes in the Git server), not at their wording.
section_agents() {
echo "# the unit agents"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return
fi
# ask PERSON QUESTION: PERSON asks garrison's operator in the app, in their
# own chat with it; prints the answer.
ask() { ask_app garrison "$1" "$2" operator; }
reply() { cat; }
# The model sometimes writes a tool call out as text instead of making it. A
# question whose answer shows no sign of the system is asked once more, and
# the retry is printed so it shows in the log.
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask bob "Which stacks run in the unit garrison? Use your tools and list their names." | reply)
if ! grep -qi grafana <<<"$answer"; then
  printf 'retry the agent answered %q; asking again\n' "$(head -c 200 <<<"$answer")"
  answer=$(ask bob "Which stacks run in the unit garrison? Call list_stacks and list their names." | reply)
fi
check "the agent answers bob in the app"  test -n "$answer"
check "its answer names grafana"           grep -qi grafana <<<"$answer"
check "it asked the gateway, as bob" grep -q "mcp: bob: " <<<"$(mcp_calls "$since" bob)"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask bob "Show me the last 20 log lines of the service grafana, and how much memory the stack grafana uses." | reply)
check "it reads logs for bob"              grep -q "mcp: bob: service_logs" <<<"$(mcp_calls "$since" bob)"
check "it reads metrics for bob"           grep -qE "mcp: bob: (service_usage|query_metrics)" <<<"$(mcp_calls "$since" bob)"
answer=$(ask bob "In the unit garrison, propose a change to the repo platform: add a file agent-bob.txt containing hello. Title: Agent smoke test bob." | reply)
check "bob's proposal is refused"          bash -c '! grep -q "Agent smoke test bob" <<<"$0"' "$(git_api "" "$api/repos/garrison/platform/changes?state=open&limit=50")"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask alice "In the unit garrison, propose a change to the repo platform: add a file agent-alice.txt containing hello. Title: Agent smoke test alice." | reply)
check "the agent proposes alice's change, as alice" grep -qE "mcp: alice: propose_(change|patch)" <<<"$(mcp_calls "$since" alice)"
prs=$(git_api "" "$api/repos/garrison/platform/changes?state=open&limit=50")
check "it waits as a change by alice" python3 -c 'import json,sys; sys.exit(not any(p["title"].startswith("Agent smoke test alice") and p["author"] == "alice" for p in json.load(sys.stdin)))' <<<"$prs"
check "nothing reached main"               test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/garrison/platform/files/agent-alice.txt")" = 404
# On failure the answer is printed, so a model that leaves out the link shows what it said instead.
links() { grep -q "$DOMAIN/c/garrison/platform/" <<<"$1" || { echo "answer: $(tr '\n' ' ' <<<"$1" | head -c 400)"; return 1; }; }
check "the answer links the change"        links "$answer"
# The turns above are counted for Prometheus (agentapi/metrics.go): the
# Agents dashboard's problems per turn, and the alert AgentTurnProblems.
check "Prometheus counts the agents' turns"   poll 120 '"agent":"[a-z0-9-]+/[a-z0-9-]+"[^]]*\},"value":\[[0-9.]+,"[1-9]' "$g/api/datasources/proxy/uid/prometheus/api/v1/query?query=sum%20by%20(agent)%20(garrison_agent_turns_total)"
# Clean up: close the proposal.
pr=$(python3 -c 'import json,sys; print(next(p["number"] for p in json.load(sys.stdin) if p["title"].startswith("Agent smoke test alice")))' <<<"$prs" 2>/dev/null)
[ -n "$pr" ] && git_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$api/repos/garrison/platform/changes/$pr"

echo "# another LLM provider, through the chat"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask alice "Add the LLM provider smoke-chat to Garrison: its API is at http://127.0.0.1:9/v1." | reply)
check "the agent proposes it, as alice"    grep -q "mcp: alice: add_provider" <<<"$(mcp_calls "$since" alice)"
provider_pr=$(git_api "" "$api/repos/garrison/config/changes?state=open&limit=50" | python3 -c '
import json,sys
print(next((p["number"] for p in json.load(sys.stdin) if p["title"] == "Add the LLM provider smoke-chat" and p["author"] == "alice"), ""))')
check "a change of providers.yaml, by alice" test -n "$provider_pr"
models_link() { grep -q "https://garrison.$DOMAIN/models?provider=smoke-chat" <<<"$1" || { echo "answer: $(tr '\n' ' ' <<<"$1" | head -c 400)"; return 1; }; }
check "the answer sends the key to the Models page" models_link "$answer"
[ -n "$provider_pr" ] && git_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$api/repos/garrison/config/changes/$provider_pr"

echo "# the check garrison/evals on garrison/config"
# A pull request that adds an agent with one case: the agent service runs
# the case in its sandboxes on the real LLM, with a fake for every tool,
# and says on the pull request how often it passed (internal/evalcheck).
# A new agent has one case to run, so the check takes a few turns, not the
# commander's dozens.
gc=$api/repos/garrison/config
printf 'description: Says hello\ntools: [suggest]\n' > "$tmp/smoke-agent.yaml"
printf 'You greet people. Answer in one short sentence.\n' > "$tmp/smoke-prompt.md"
cat > "$tmp/smoke-evals.yaml" <<'CASES'
- name: greets
  say: "Say hello to alice."
  expect:
    not: [ask_agent]
    answer: { matches: 'hello|hi', min: 2 }
CASES
evals_pr=$(REPO=$gc propose_config evals-smoke "A smoke agent, with its evals" \
  agents/smoke/agent.yaml="$tmp/smoke-agent.yaml" agents/smoke/prompt.md="$tmp/smoke-prompt.md" agents/smoke/evals.yaml="$tmp/smoke-evals.yaml")
evals_head=$(git_api "" "$gc/changes/$evals_pr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])' 2>/dev/null)
# evals_state: the state of the pull request's status garrison/evals.
evals_state() {
  git_api "" "$gc/checks/$evals_head" | python3 -c '
import json,sys
print(next((s["state"] for s in json.load(sys.stdin) or [] if s["context"] == "garrison/evals"), ""))'
}
evals_ran() { [ -n "$(evals_state)" ]; }
evals_ended() { case $(evals_state) in success|warning|failure) return 0 ;; esac; return 1; }
check "the check garrison/evals takes it up"  until_true 180 evals_ran
check "and ends"                              until_true 900 evals_ended
evals_comment() {
  comments_of "$gc" "$evals_pr" | python3 -c '
import json,sys
print("\n".join(c["body"] for c in json.load(sys.stdin) if "garrison/evals" in c["body"]))'
}
check "its comment has the case, new, and how often it passed" \
  bash -c 'grep -qE "^\| smoke \| greets \| new \| [0-9]/3" <<<"$0" || { echo "$0" | head -8; exit 1; }' "$(evals_comment)"
[ $failed -eq 0 ] || echo "      state: $(evals_state)"
[ -n "$evals_pr" ] && git_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$gc/changes/$evals_pr"

echo "# the scout's browser, under gVisor"
# The command web, as the scout runs it, in the image made for it: Chromium
# under gVisor reads a page built by JavaScript and takes a picture of it.
# The page comes from a pod next to it, so no model and no internet.
own_image() { [[ $(agent_image "$1") == "$(sandbox_image)"-* ]]; }
check "the scout's image is built, from its packages"  until_true 900 own_image scout
check "and the designer's"                 until_true 900 own_image designer
check "the shared image has no browser"    test -z "$(image_pod smoke-plain -- sh -c 'command -v chromium-browser ffmpeg || true' 2>&1)"
image_pod smoke-page -d -- node -e '
require("http").createServer((q, r) => { r.setHeader("Content-Type", "text/html");
  r.end("<title>Smoke page</title><p id=p></p><script>document.getElementById(\"p\").textContent = \"built by \" + \"script\"</script>") }).listen(8000)'
page_ip=$(kubectl --namespace garrison-check get pod smoke-page -o jsonpath='{.status.podIP}')
read_page=$(image_pod smoke-read -g -a scout -- web read "http://$page_ip:8000/" 2>&1)
check "it reads a page built by JavaScript" bash -c 'grep -q "Title: Smoke page" <<<"$0" && grep -q "built by script" <<<"$0" || { echo "$0" | head -5; exit 1; }' "$read_page"
shot=$(image_pod smoke-shot -g -a scout -- sh -c "web shot http://$page_ip:8000/ /tmp/p.png 390x844 >/dev/null && head -c 8 /tmp/p.png | od -An -c" 2>&1)
check "and takes a picture of it"          grep -q P <<<"$shot"
kubectl --namespace garrison-check delete pod smoke-page --wait=false >/dev/null 2>&1

echo "# a sandbox lost with its volume: the chat goes on"
# bob's chat with the operator from above. Its sandbox and its workspace are
# deleted; the next message gets a new one, whose session comes from the
# database (sandbox/session.mjs).
bobs=$(talk_chat bob garrison operator)
bobs_pod() {
  kubectl --namespace garrison-sandboxes get pods --field-selector status.phase=Running --output json | python3 -c '
import json,sys
print(next((p["metadata"]["name"] for p in json.load(sys.stdin)["items"] if p["metadata"].get("annotations", {}).get("garrison.chat") == sys.argv[1]), ""))' "$bobs"
}
ask bob "Remember the word marmalade for later. Answer with one word: ok." >/dev/null
pod=$(bobs_pod)
check "bob's chat has a sandbox"           test -n "$pod"
# The session as its file has it, and as the database does.
kept() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT coalesce(sum(length(data)), 0) FROM agent_session_data WHERE name = '$pod'"; }
in_file() { in_sandbox "$pod" sh -c 'cat /data/sessions/*.jsonl | wc -c' | tr -d ' '; }
same_size() { local a; a=$(in_file) && [ "$a" -gt 0 ] && [ "$(kept)" = "$a" ]; }
check "its session is in the database, whole" until_true 60 same_size
before=$(kept)
kubectl --namespace garrison-sandboxes delete pod "$pod" --wait >/dev/null
kubectl --namespace garrison-sandboxes delete persistentvolumeclaim "$pod" --wait --timeout 60s >/dev/null
answer=$(ask bob "Which word did I ask you to remember? Answer with that word.")
check "the agent still knows the word"     grep -qi marmalade <<<"$answer"
# What the turn added follows within two seconds. The log is read to its end:
# it holds all Pi says, and grep -q would leave kubectl a broken pipe.
went_on() { [ "$(kept)" -gt "$before" ] && [ -n "$(kubectl --namespace garrison-sandboxes logs "$pod" 2>&1 | grep "^session: went on from")" ]; }
check "from its session, not from the chat's messages" until_true 30 went_on
check "and is told that its workspace is new" in_sandbox "$pod" test -s /data/work/RESTORED.md
echo "      $(kubectl --namespace garrison logs deployment/agents --tail 400 | grep -o 'started for [^ ]*, chat .* in [0-9.]*m\?s$' | tail -3 | tr '\n' ';')"
}
