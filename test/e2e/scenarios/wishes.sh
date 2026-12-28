# shellcheck shell=bash
# wishes: two more rough wishes (docs/blueprints.md), after films. alice
# wants one page where all her things are: the blueprint homepage has no
# ready software, so the agents write the page, from the blueprint's brief
# and tests; it is up when it greets her and leads to todo. Then one that no
# blueprint is for, music in the car: the commander says so, she chooses to
# have it found out first, the scout reads the real web, and what comes out
# is a draft of a blueprint with its sources in the unit research, and
# nothing built. In todo people decide, so alice merges what the agents
# propose for the page. From the fixture deploy.
section_wishes() {
echo "# one page for everything"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return 0
fi
local hp cid answer since before open_before host page r x missing drafts repo name links
check "alice signs in to the app"          until_true 120 home_login alice
# apps_now: the environments deployed now, "UNIT/APP@ENV HOST", one per line.
apps_now() { garrison applied | awk '$1 == "app" {print $2, $3}' | sort; }
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
hp=$api/repos/todo
# alice_merges: as people decide in todo (human in the loop), what
# the agents propose waits for her: she merges every open change of an agent's
# in the unit's repos, the pages' own first, their settings after. Those open
# before she asked are not hers to answer now.
unit_changes() {
  local n
  for n in $(git_api "" "$api/units/todo/repos" | python3 -c 'import json,sys; [print(n) for n in sorted((r["name"] for r in json.load(sys.stdin)), key=lambda n: n == "config")]'); do
    changes_py "$n" open '[print(sys.argv[1], c["number"]) for c in cs]' "$n"
  done | grep .
}
alice_merges() {
  local n c
  while read -r n c; do
    grep -qxF "$n $c" <<<"$open_before" && continue
    [ "$(merge "$n" alice "$c")" = 200 ] && echo "      alice merges $n #$c"
  done <<<"$(unit_changes)"
}
before=$(apps_now)
open_before=$(unit_changes) || true
cid=$(chat_start alice garrison/commander)
check "alice starts a chat with the commander" test -n "$cid"
answer=$(chat_say alice "${cid:-0}" "Nobody here ever finds anything. Can we have one page where all our things are? So far that is only the todo list.")
check "it looks for how this is done here" grep -q "mcp: alice: read_blueprint" <<<"$(mcp_calls "$since" alice)"
check "it says what she would get"         test -n "$answer"
check "nothing is made before her yes"     test "$(apps_now)" = "$before"
answer=$(ASK_WAIT=1800 chat_say alice "${cid:-0}" "Only the todo list for now, in the unit todo, and I don't mind how it looks. Yes, that sounds good. Please do it.")
# start_page: the hostname below the domain of a new app of main whose page,
# opened by alice, leads to todo and greets her; else says what is missing.
start_page() {
  local app h
  while read -r app h; do
    case $app in *@main) ;; *) continue ;; esac
    grep -qF "$app $h" <<<"$before" && continue
    sso_login "$tmp/start.jar" "https://$h.$DOMAIN/" "$TEST_PASSWORD" "$tmp/start.html" alice >/dev/null 2>&1
    web -b "$tmp/start.jar" "https://$h.$DOMAIN/" > "$tmp/start.html" 2>/dev/null
    grep -qE "https://(todo\.)?todo\.$DOMAIN" "$tmp/start.html" && grep -qi alice "$tmp/start.html" && { echo "$h"; return 0; }
    echo "the page at https://$h.$DOMAIN/ has no link to the todo list, or does not greet me by name"
    return 1
  done <<<"$(apps_now)"
  echo "there is no new page yet"
  return 1
}
# page_up: the start page is there, once alice merged what waits for her.
page_up() { alice_merges >&3; start_page; }
exec 3>&1
for r in 1 2 3; do
  until_idle 2400 600 page_up && break
  missing=$(start_page)
  echo "      round $r, still missing: $missing"
  [ "$r" -lt 3 ] || break
  answer=$(ASK_WAIT=1800 chat_say alice "${cid:-0}" "It is not done yet: $missing. Please have it finished, merged and online, then tell me.")
done
check "a page the agents wrote leads to todo and greets her" start_page
host=$(start_page) || host=
check "it asks for a sign-in"              status_is 302 "${host:-none}" / 60
# Its links are in one file, and its code has the tests of the brief.
links_repo() {
  local n
  for n in $(git_api "" "$api/units/todo/repos" | python3 -c 'import json,sys; [print(r["name"]) for r in json.load(sys.stdin)]'); do
    grep -q "todo" <<<"$(git_api "" -f "$api/repos/todo/$n/raw/links.yaml?ref=main" 2>/dev/null)" && { echo "$n"; return 0; }
  done
  return 1
}
check "its links are in links.yaml"        links_repo
check "alice is told where"                until_true 600 said_to alice "${host:-none}.$DOMAIN"

echo "# a wish nobody has written down"
check "alice makes the unit research"      test "$(make_unit research "research: what we look into, with its sources")" = 200
research_there() { git_api "" -f -o /dev/null "$api/repos/research/config/raw/members.yaml?ref=main" 2>/dev/null; }
check "it has its config"                  until_true 120 research_there
before=$(apps_now)
cid=$(chat_start alice garrison/commander)
answer=$(chat_say alice "${cid:-0}" "I'd love to have my own music in the car, without paying for a subscription. How could that work?")
check "it says there is no ready plan"     grep -qiE "no ready|not? .{0,20}plan|new (for|to) garrison|nobody has|not tried" <<<"$(tr '\n' ' ' <<<"$answer")"
answer=$(ASK_WAIT=1800 chat_say alice "${cid:-0}" "Please find out first, and build nothing yet. I have about 9000 songs as files on a disk, an Android phone, and a car with Android Auto. On the way there is often no reception.")
# draft: the repo of research with a draft of a blueprint on main.
draft() {
  local n
  for n in $(git_api "" "$api/units/research/repos" 2>/dev/null | python3 -c 'import json,sys; [print(r["name"]) for r in json.load(sys.stdin)]' 2>/dev/null); do
    git_api "" -f -o /dev/null "$api/repos/research/$n/raw/blueprint/blueprint.yaml?ref=main" 2>/dev/null && { echo "$n"; return 0; }
  done
  echo "no draft on main of a repo of research"
  return 1
}
if ! until_idle 2400 600 draft; then
  echo "      $(draft); it said: $(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ASK_WAIT=1800 chat_say alice "${cid:-0}" "Please run the chain find-out for it now, to its end: the draft with its sources in the unit research, merged.")
  until_idle 2400 600 draft
fi
check "a draft of a plan is in research"   draft
repo=$(draft) || repo=none
# As it would stand in garrison/config, by the same check.
x=$tmp/draft/blueprints/draft; mkdir -p "$x/stacks"
for name in $(git_api "" "$api/repos/research/$repo/tree?ref=main" | python3 -c 'import json,sys; [print(e["path"].removeprefix("blueprint/")) for e in json.load(sys.stdin) if e["type"] == "file" and e["path"].startswith("blueprint/")]'); do
  mkdir -p "$(dirname "$x/$name")"
  git_api "" "$api/repos/research/$repo/raw/blueprint/$name?ref=main" > "$x/$name"
done
check "it is a blueprint as Garrison reads them" garrison validate --repo garrison/config "$tmp/draft"
links=$(git_api "" "$api/repos/research/$repo/tree?ref=main" | python3 -c 'import json,sys; [print(e["path"]) for e in json.load(sys.stdin) if e["path"].startswith("notes/") and e["path"].endswith(".md")]' | while read -r name; do
  git_api "" "$api/repos/research/$repo/raw/$name?ref=main" </dev/null; done | grep -oE 'https://[^ )>"]+' | sort -u)
check "with its sources, from more than one site" test "$(sed -E 's#https://([^/]+).*#\1#' <<<"$links" | sort -u | wc -l)" -ge 2
new_apps() { comm -13 <(echo "$before") <(apps_now) | grep -v '^research/'; }
check "and nothing is built"               test -z "$(new_apps)"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 800 <<<"$answer" | tr '\n' ' ')"
}
