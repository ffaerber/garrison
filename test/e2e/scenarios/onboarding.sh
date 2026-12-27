# shellcheck shell=bash
# onboarding: someone new, who does not know Garrison, gets to know it, and
# it gets to know them (docs/ontology.md, "People, their things, and which
# way things flow"). alice, in no unit besides garrison, says hello to the
# commander in the app; it asks about her life; she tells it, in her words,
# what she lives in, what she has (a freeze dryer for about 2900 euros,
# solar, a spare PC), what she does and what she is curious about
# (growing mushrooms); it says back what it understood and what it would
# set up; on her yes the operator makes her home a unit, with her
# situation and inventory, and her curiosity a research topic. Checked by
# what exists afterwards, and that nothing said to her uses Garrison's own
# words (docs/scenarios.md, "Ask as people do"). From the fixture models.
section_onboarding() {
echo "# someone new says hello"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return 0
fi
# garrison_words TEXT: TEXT, without its links, uses Garrison's own words.
garrison_words() { sed -E 's#https?://[^ )>]+##g' <<<"$1" | grep -oiwE 'templates?|stacks?|repos?|repository|chains?|routines?|config|yaml|create_repo|ask_agent|find_agents|propose_[a-z_]+' | sort -u | tr '\n' ' '; }
plain() { local w; w=$(garrison_words "$1"); [ -z "$w" ] || { echo "Garrison's words: $w; it said: $(head -c 300 <<<"$1" | tr '\n' ' ')"; return 1; }; }
cid=$(chat_start alice garrison/commander)
check "alice starts a chat with the commander" test -n "$cid"
answer=$(chat_say alice "${cid:-0}" "Hi! A friend set this up for me. What can it do for me?")
check "it asks about her life"             grep -qiwE 'live|living|home|house|flat' <<<"$answer"
check "in her words"                       plain "$answer"

echo "# she tells it about her life, in her words"
answer=$(chat_say alice "${cid:-0}" "I live in an old farmhouse that I own, with my partner. On the roof we have solar panels with an EcoFlow battery; we use the power ourselves, we don't sell it. Our network is UniFi. In the kitchen there's a freeze dryer I bought last spring for about 2900 euros, and in the cellar a spare PC. I'm a nurse; I love cooking and I'm curious about growing mushrooms at home. Maybe one day that could earn a bit on the side.")
check "it says back what it understood"    bash -c 'grep -qi freeze <<<"$0" && grep -qi mushroom <<<"$0"' "$answer"
check "in her words"                       plain "$answer"

echo "# on her yes, her home and her curiosity are set up"
answer=$(ASK_WAIT=900 chat_say alice "${cid:-0}" "Yes, that's right, please set it up.")
# home_unit: the unit, besides garrison and research, whose config lists
# her freeze dryer in assets.yaml. The file is read whole before grep looks:
# grep -q closes a pipe at its first hit, curl then fails, and with pipefail
# the hit counted as none.
home_unit() {
  local u
  for u in $(git_api "" "$api/units" | python3 -c 'import json,sys; [print(o["name"]) for o in json.load(sys.stdin) if o["name"] not in ("garrison", "research")]'); do
    grep -qi freeze <<<"$(git_api "" "$api/repos/$u/config/raw/assets.yaml" 2>/dev/null)" && { echo "$u"; return 0; }
  done
  return 1
}
mushrooms() { for r in $(git_api "" "$api/units/research/repos" | python3 -c 'import json,sys; [print(r["name"]) for r in json.load(sys.stdin)]' 2>/dev/null); do grep -qi mushroom <<<"$(git_api "" "$api/repos/research/$r/raw/topics.md" 2>/dev/null)" && return 0; done; return 1; }
if ! until_true 300 home_unit >/dev/null; then
  printf 'retry nothing was set up; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ASK_WAIT=900 chat_say alice "${cid:-0}" "Please hand it to the operator now with ask_agent, mode answer, to load its skill onboarding: a unit home with unit.yaml (role consumer), situation.md and assets.yaml (the farmhouse, solar panels, EcoFlow battery, UniFi network, freeze dryer bought 2025 for 2900 EUR, spare PC), and the unit research with a topic mushrooms.")
fi
home=$(until_true 300 home_unit >/dev/null && home_unit)
check "her home is a unit of its own"      test -n "$home"
hc=$api/repos/${home:-none}/config/raw
check "with her things, and what the freeze dryer cost" bash -c 'grep -qi freeze <<<"$0" && grep -q 2900 <<<"$0" && grep -qiE "pc|computer" <<<"$0"' "$(git_api "" "$hc/assets.yaml")"
check "a consumer"                         grep -qE '^role: *consumer' <<<"$(git_api "" "$hc/unit.yaml")"
check "and her situation, in her words"    bash -c 'grep -qi nurse <<<"$0" && grep -qi mushroom <<<"$0"' "$(git_api "" "$hc/situation.md")"
check "growing mushrooms is followed for her" until_true 300 mushrooms
check "she is told where, in her words"    plain "$answer"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 600 <<<"$answer" | tr '\n' ' ')"
}
