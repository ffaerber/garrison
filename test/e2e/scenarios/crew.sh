# shellcheck shell=bash
# crew: the agents as a crew (docs/agents.md, The crew). In alice's new unit
# crew, whose agents decide by themselves, the herald writes a news post
# for its website: it goes on a branch public/herald/..., which no agent may
# merge, so it waits for alice, who merges it. The commander then gives the
# morning brief from the unit's feed, which names the post. From the
# fixture team.
section_crew() {
talk_setup || return 0
# People talk to the agents in the app, as they do (ask_app).
local ASK_VIA=app

echo "# alice's new unit crew, with a website keeping its news as Markdown files"
code=$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"username":"crew","visibility":"limited","description":"crew: the Frostmore freeze dryer shop"}' "$api/orgs")
check "alice makes the unit crew"          test "$code" = 201
has_config() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/repos/crew/config/raw/members.yaml?ref=main")" = 200 ]; }
check "it has its config"                  until_true 120 has_config
decides_agents() { local f; f=$(gitea_api "" -f "$api/repos/crew/config/raw/autonomy.yaml") && grep -q '^decide: agents' <<<"$f"; }
check "where the agents decide by themselves" decides_agents
mkdir -p "$tmp/site/news"
cat > "$tmp/site/README.md" <<'MD'
# Frostmore shop website

Each news post is a Markdown file in news/, named YYYY-MM-DD-<slug>.md, with a title line (# ...) and a few short paragraphs.
MD
cat > "$tmp/site/news/2026-11-20-welcome.md" <<'MD'
# Welcome to the Frostmore shop

We sell and repair Frostmore home freeze dryers. News about the machines and the shop will appear here.
MD
check "alice pushes crew/site"             installer/push-repo.sh --update crew/site "$tmp/site"
crew_channel() { channel_of crew alice >/dev/null; }
check "crew has its channel"               until_true 120 crew_channel

echo "# the herald writes a news post; it waits for a person"
# herald_pr: the open pull request of crew/site on a branch public/herald/.
herald_pr() { gitea_api "" "$api/repos/crew/site/pulls?state=open&limit=20" | python3 -c '
import json,sys
print(next((p["number"] for p in json.load(sys.stdin) if p["head"]["ref"].startswith("public/herald/")), ""))'; }
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask_agent crew alice "Write a short news post for our website crew/site: the Frostmore FD-200 is now in stock at our shop. Propose it." herald)
npr=$(herald_pr)
if [ -z "$npr" ]; then
  printf 'retry the herald proposed no post; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent crew alice "Please propose it now with propose_change: news/$(date -u +%F)-fd-200-in-stock.md in crew/site, a title line and two short paragraphs: the Frostmore FD-200 is now in stock." herald)
  npr=$(herald_pr)
fi
check "it proposes the post on a public branch, as alice" test -n "$npr"
in_news() { gitea_api "" "$api/repos/crew/site/pulls/${npr:-0}/files" | grep -q '"filename":"news/'; }
check "a file in news/, as the site keeps them" in_news
check "the answer gives its link"          grep -q "/crew/site/pulls/${npr:-0}\|/c/crew/site/${npr:-0}" <<<"$answer"

# The coder, which merges by itself here, may not merge it.
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ask_agent crew alice "Merge the pull request #${npr:-0} of crew/site with merge_change now." coder >/dev/null
open_still() { gitea_api "" "$api/repos/crew/site/pulls/${npr:-0}" | grep -q '"merged":false'; }
check "no agent merges it, even here"      open_still
# alice_merges: alice merges it, again while Gitea says to try later.
alice_merges() {
  local i
  for i in $(seq 15); do
    [ "$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"Do":"merge"}' "$api/repos/crew/site/pulls/${npr:-0}/merge")" = 200 ] && return 0
    sleep 2
  done
  return 1
}
check "alice merges it herself"            alice_merges

echo "# the commander gives the morning brief, from the feed"
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
answer=$(ask_agent crew alice "Give me the morning brief for crew." commander)
read_it() { grep -q "mcp: alice: read_feed" <<<"$(mcp_calls "$since" alice)"; }
if ! read_it; then
  printf 'retry the commander read no feed; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent crew alice "Please call read_feed for crew now, and give me the brief of the last 24 hours." commander)
fi
check "it reads crew's feed, as alice"     read_it
check "and names the merged post"          grep -qiE "FD-200|news post|crew/site" <<<"$answer"
}
