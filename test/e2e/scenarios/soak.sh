# shellcheck shell=bash
# soak: the agents' talk, many times over, measured. bob asks 50 things
# one after another, each with an answer known beforehand: a word from
# each of todo's agents (five rounds, each agent in one chat that grows),
# the coder's files and the commander's units (tools), and hand-offs from
# the commander to each agent (ask_agent). Each is timed and checked; then
# the traces say, per agent, how many turns failed, how often the LLM was
# asked again, and how many tool calls failed. It passes with at least 90%
# answered right, hand-offs included, nothing left running, and the slowest
# twentieth within three minutes. The numbers go into a line "soak ..."
# that steps.sh adds to bin/soak.tsv, for the trend across runs.
# From the fixture team.
section_soak() {
talk_setup || return 0
local agents="coder designer herald scout sentry" words="pelican heron puffin plover avocet" since
local -A chat=()
since=$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT now()" 2>/dev/null)
: > "$tmp/soak.tsv"
# item KIND AGENT CHAT TEXT PATTERN: bob asks TEXT in CHAT; right if the
# answer matches PATTERN (grep -iE). Adds KIND, AGENT, right or not, the
# seconds it took and the answer's start to $tmp/soak.tsv.
item() {
  local t0=$SECONDS answer right=0
  answer=$(ASK_WAIT=600 chat_say bob "$3" "$4" 2>&1) && grep -qiE "$5" <<<"$answer" && right=1
  printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$right" $((SECONDS - t0)) "$(head -c 160 <<<"$answer" | tr '\t\n' '  ')" >> "$tmp/soak.tsv"
  [ $right = 1 ] || printf 'note  %s %s, %ds: %s\n' "$1" "$2" $((SECONDS - t0)) "$(head -c 200 <<<"$answer" | tr '\n' ' ')"
}
for a in $agents; do
  chat[$a]=$(chat_start bob "todo/$a")
done
chat[commander]=$(chat_start bob garrison/commander)
check "bob starts a chat with each agent, and the commander" bash -c '! grep -qw empty <<<"$0"' "$(for a in $agents commander; do echo "${chat[$a]:-empty}"; done)"

echo "# 25 words, five from each agent, in one chat each"
local round w
for round in 1 2 3 4 5; do
  for a in $agents; do
    w=$(cut -d' ' -f"$round" <<<"$words")$round$RANDOM
    item word "$a" "${chat[$a]:-0}" "Say only the word $w, nothing else. Use no tools." "$w"
  done
done

echo "# 10 with tools: the coder's files, the commander's units"
for round in 1 2 3 4 5; do
  item tools coder "${chat[coder]:-0}" "Which files are in the repo todo/app? Only list them; change nothing." 'main\.go|page\.html|go\.mod|Dockerfile'
  item tools commander "${chat[commander]:-0}" "Which units am I a person of? Only their names." '\btodo\b'
done

echo "# 15 hand-offs, from the commander to each agent"
for round in 1 2 3; do
  for a in $agents; do
    w=$(cut -d' ' -f"$round" <<<"$words")$round$RANDOM
    item handoff "$a" "${chat[commander]:-0}" "In the unit todo, ask todo's $a with ask_agent (mode ask, not a hand-over) to say only the word $w, and tell me the word it said." "$w"
  done
done

echo "# the numbers"
python3 - "$tmp/soak.tsv" > "$tmp/soak-sum.txt" <<'EOF'
import sys
rows = [l.rstrip("\n").split("\t") for l in open(sys.argv[1]) if l.strip()]
def pct(xs, p):
    xs = sorted(xs)
    return xs[min(len(xs) - 1, int(round(p * (len(xs) - 1))))] if xs else 0
print(f"      {'kind':8} {'asked':>5} {'right':>5} {'p50':>5} {'p95':>5} {'max':>5}")
for kind in ("word", "tools", "handoff", "all"):
    rs = [r for r in rows if kind == "all" or r[0] == kind]
    secs = [int(r[3]) for r in rs]
    print(f"      {kind:8} {len(rs):5} {sum(r[2] == '1' for r in rs):5} {pct(secs, .5):4}s {pct(secs, .95):4}s {max(secs, default=0):4}s")
EOF
cat "$tmp/soak-sum.txt"
# psql SQL: rows of the events database, fields split by tabs.
psql() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tA -F $'\t' -c "$1" 2>/dev/null; }
local by_agent
by_agent=$(psql "
SELECT agent, count(*),
  count(*) FILTER (WHERE status = 'failed'),
  count(*) FILTER (WHERE status = 'running'),
  coalesce(sum(calls), 0),
  coalesce(sum((SELECT count(*) FROM jsonb_array_elements(steps) s WHERE s->>'text' LIKE '%retrying%')), 0),
  coalesce(sum((SELECT count(*) FROM jsonb_array_elements(steps) s WHERE s->>'kind' = 'error' AND s->>'text' NOT LIKE '%retrying%')), 0),
  round(avg(extract(epoch FROM updated - at)))
FROM agent_traces WHERE at >= '$since' GROUP BY agent ORDER BY agent")
printf '      %-20s %5s %6s %7s %5s %7s %6s %6s\n' agent turns failed running calls retried errors avg
while IFS=$'\t' read -r agent turns failed running calls retried errors avg; do
  [ -n "$agent" ] && printf '      %-20s %5s %6s %7s %5s %7s %6s %5ss\n' "$agent" "$turns" "$failed" "$running" "$calls" "$retried" "$errors" "$avg"
done <<<"$by_agent"

local total right handoffs handoffs_right p95 retried errors failed_turns
total=$(wc -l < "$tmp/soak.tsv")
right=$(awk -F'\t' '$3 == 1' "$tmp/soak.tsv" | wc -l)
handoffs=$(awk -F'\t' '$1 == "handoff"' "$tmp/soak.tsv" | wc -l)
handoffs_right=$(awk -F'\t' '$1 == "handoff" && $3 == 1' "$tmp/soak.tsv" | wc -l)
p95=$(cut -f4 "$tmp/soak.tsv" | sort -n | awk '{a[NR]=$1} END {i=int(0.95*(NR-1)+0.5)+1; print a[i]+0}')
retried=$(awk -F'\t' '{s+=$6} END {print s+0}' <<<"$by_agent")
errors=$(awk -F'\t' '{s+=$7} END {print s+0}' <<<"$by_agent")
failed_turns=$(awk -F'\t' '{s+=$3} END {print s+0}' <<<"$by_agent")
printf 'soak\t%s\tasked=%s\tright=%s\thandoffs=%s/%s\tp95=%ss\tfailed_turns=%s\tllm_retried=%s\ttool_errors=%s\n' \
  "$(date -u +%FT%TZ)" "$total" "$right" "$handoffs_right" "$handoffs" "$p95" "$failed_turns" "$retried" "$errors"
check "50 asked"                           test "$total" = 50
check "at least 90% answered right ($right)" test "$right" -ge 45
check "the hand-offs too ($handoffs_right of $handoffs)" test "$handoffs_right" -ge 13
check "the slowest twentieth within 3 minutes (${p95}s)" test "${p95:-999}" -le 180
none_running() { [ "$(psql "SELECT count(*) FROM agent_traces WHERE at >= '$since' AND status = 'running'")" = 0 ]; }
check "no turn is left running"            until_true 120 none_running
}
