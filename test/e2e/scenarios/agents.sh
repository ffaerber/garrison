# shellcheck shell=bash
# agents: the agents answer people in their chats in the app and propose
# through the gateway's MCP tools, with the rights of the person who asks. They talk to the real
# LLM, so answers vary; the checks look at what the agents did (tools called,
# changes in Gitea), not at their wording.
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
check "bob's proposal is refused"          bash -c '! grep -q "Agent smoke test bob" <<<"$0"' "$(gitea_api "" "$api/repos/garrison/platform/pulls?state=open&limit=50")"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask alice "In the unit garrison, propose a change to the repo platform: add a file agent-alice.txt containing hello. Title: Agent smoke test alice." | reply)
check "the agent proposes alice's change, as alice" grep -qE "mcp: alice: propose_(change|patch)" <<<"$(mcp_calls "$since" alice)"
prs=$(gitea_api "" "$api/repos/garrison/platform/pulls?state=open&limit=50")
check "it waits as a pull request by alice" python3 -c 'import json,sys; sys.exit(not any(p["title"].startswith("Agent smoke test alice") and p["user"]["login"] == "alice" for p in json.load(sys.stdin)))' <<<"$prs"
check "nothing reached main"               test "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/repos/garrison/platform/contents/agent-alice.txt")" = 404
# On failure the answer is printed, so a model that leaves out the link shows what it said instead.
links() { grep -q "git.$DOMAIN/garrison/platform/pulls/" <<<"$1" || { echo "answer: $(tr '\n' ' ' <<<"$1" | head -c 400)"; return 1; }; }
check "the answer links the change"        links "$answer"
# The turns above are counted for Prometheus (agentapi/metrics.go): the
# Agents dashboard's problems per turn, and the alert AgentTurnProblems.
check "Prometheus counts the agents' turns"   poll 120 '"agent":"[a-z0-9-]+/[a-z0-9-]+"[^]]*\},"value":\[[0-9.]+,"[1-9]' "$g/api/datasources/proxy/uid/prometheus/api/v1/query?query=sum%20by%20(agent)%20(garrison_agent_turns_total)"
# Clean up: close the proposal.
pr=$(python3 -c 'import json,sys; print(next(p["number"] for p in json.load(sys.stdin) if p["title"].startswith("Agent smoke test alice")))' <<<"$prs" 2>/dev/null)
[ -n "$pr" ] && gitea_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$api/repos/garrison/platform/pulls/$pr"

echo "# another LLM provider, through the chat"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask alice "Add the LLM provider smoke-chat to Garrison: its API is at http://127.0.0.1:9/v1." | reply)
check "the agent proposes it, as alice"    grep -q "mcp: alice: add_provider" <<<"$(mcp_calls "$since" alice)"
provider_pr=$(gitea_api "" "$api/repos/garrison/config/pulls?state=open&limit=50" | python3 -c '
import json,sys
print(next((p["number"] for p in json.load(sys.stdin) if p["title"] == "Add the LLM provider smoke-chat" and p["user"]["login"] == "alice"), ""))')
check "a pull request on providers.yaml, by alice" test -n "$provider_pr"
models_link() { grep -q "https://$DOMAIN/models?provider=smoke-chat" <<<"$1" || { echo "answer: $(tr '\n' ' ' <<<"$1" | head -c 400)"; return 1; }; }
check "the answer sends the key to the Models page" models_link "$answer"
[ -n "$provider_pr" ] && gitea_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$api/repos/garrison/config/pulls/$provider_pr"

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
evals_head=$(gitea_api "" "$gc/pulls/$evals_pr" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head"]["sha"])' 2>/dev/null)
# evals_state: the state of the pull request's status garrison/evals.
evals_state() {
  gitea_api "" "$gc/commits/$evals_head/status" | python3 -c '
import json,sys
print(next((s["status"] for s in json.load(sys.stdin).get("statuses") or [] if s["context"] == "garrison/evals"), ""))'
}
evals_ran() { [ -n "$(evals_state)" ]; }
evals_ended() { case $(evals_state) in success|warning|failure) return 0 ;; esac; return 1; }
check "the check garrison/evals takes it up"  until_true 180 evals_ran
check "and ends"                              until_true 900 evals_ended
evals_comment() {
  gitea_api "" "$gc/issues/$evals_pr/comments" | python3 -c '
import json,sys
print("\n".join(c["body"] for c in json.load(sys.stdin) if "garrison/evals" in c["body"]))'
}
check "its comment has the case, new, and how often it passed" \
  bash -c 'grep -qE "^\| smoke \| greets \| new \| [0-9]/3" <<<"$0" || { echo "$0" | head -8; exit 1; }' "$(evals_comment)"
[ $failed -eq 0 ] || echo "      state: $(evals_state)"
[ -n "$evals_pr" ] && gitea_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$gc/pulls/$evals_pr"

echo "# the scout's browser, under gVisor"
# The command web of the sandbox image, as the scout runs it: Chromium
# under gVisor reads a page built by JavaScript and takes a picture of it.
# The page comes from a pod next to it, so no model and no internet.
image_pod smoke-page -d -- node -e '
require("http").createServer((q, r) => { r.setHeader("Content-Type", "text/html");
  r.end("<title>Smoke page</title><p id=p></p><script>document.getElementById(\"p\").textContent = \"built by \" + \"script\"</script>") }).listen(8000)'
page_ip=$(kubectl --namespace garrison-check get pod smoke-page -o jsonpath='{.status.podIP}')
read_page=$(image_pod smoke-read -g -- web read "http://$page_ip:8000/" 2>&1)
check "it reads a page built by JavaScript" bash -c 'grep -q "Title: Smoke page" <<<"$0" && grep -q "built by script" <<<"$0" || { echo "$0" | head -5; exit 1; }' "$read_page"
shot=$(image_pod smoke-shot -g -- sh -c "web shot http://$page_ip:8000/ /tmp/p.png 390x844 >/dev/null && head -c 8 /tmp/p.png | od -An -c" 2>&1)
check "and takes a picture of it"          grep -q P <<<"$shot"
kubectl --namespace garrison-check delete pod smoke-page --wait=false >/dev/null 2>&1
}
