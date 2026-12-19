# shellcheck shell=bash
# crowd: many talking to the agents at once. alice, bob and carol ask six
# things at the same moment (the commander each, the same coder two of
# them, the scout), each with a word of its own: each gets their own word
# and nobody else's. A second message while an agent still answers is
# refused plainly, and the first answer still comes. A routine of the
# scout runs while bob talks to the scout. Two agents change one repo at
# the same time, for two people: each change holds its own file only.
# From the fixture team.
section_crowd() {
talk_setup || return 0
# ask_bg N WHO ID TEXT: WHO asks TEXT in their chat ID, in the background:
# the stream to $tmp/crowd-N.sse, its status to .code, its seconds to .secs.
ask_bg() {
  ( local t0=$SECONDS
    api_as "$2" "/v1/chats/$3/messages" --max-time 900 -o "$tmp/crowd-$1.sse" -w '%{http_code}' -X POST \
      -H "Origin: https://app.$DOMAIN" -H 'Content-Type: application/json' --data-binary "$(json_obj text="$4")" > "$tmp/crowd-$1.code"
    echo $((SECONDS - t0)) > "$tmp/crowd-$1.secs" ) &
}
local n who agent w id
local -a whos=() agents=() words=() pids=()
echo "# six at once: alice, bob and carol, the commander, the coder, the scout"
for spec in alice:garrison/commander bob:garrison/commander carol:garrison/commander alice:todo/coder bob:todo/coder carol:todo/scout; do
  whos+=("${spec%%:*}") agents+=("${spec#*:}") words+=("crowd$RANDOM$RANDOM")
done
rm -f "$tmp"/crowd-*
for n in "${!whos[@]}"; do
  id=$(chat_start "${whos[$n]}" "${agents[$n]}")
  [ -n "$id" ] || echo "note  ${whos[$n]} could not start a chat with ${agents[$n]}"
  echo "$id" > "$tmp/crowd-$n.chat"
done
for n in "${!whos[@]}"; do
  ask_bg "$n" "${whos[$n]}" "$(cat "$tmp/crowd-$n.chat")" "Say only the word ${words[$n]}, nothing else. Use no tools."
  pids+=($!)
done
wait "${pids[@]}"
# own N: answer N has its own word and none of the others'.
own() {
  local text i
  text=$(chat_done "$tmp/crowd-$1.sse") || return 1
  grep -qi "${words[$1]}" <<<"$text" || { echo "not its word: $(head -c 200 <<<"$text")"; return 1; }
  for i in "${!words[@]}"; do
    [ "$i" = "$1" ] || ! grep -qi "${words[$i]}" <<<"$text" || { echo "another's word: ${words[$i]}"; return 1; }
  done
}
for n in "${!whos[@]}"; do
  check "${whos[$n]} gets ${agents[$n]}'s answer, their own word only ($(cat "$tmp/crowd-$n.secs" 2>/dev/null)s)" own "$n"
done

echo "# a second message while the coder still answers"
id=$(cat "$tmp/crowd-4.chat")
# A turn that takes a while: the second message comes while it runs.
ask_bg 6 bob "$id" "In your workspace, run the command sleep 40 with bash, then list the files of the repo todo/app. Change nothing."
working() { api_send bob GET "/v1/chats/$id" >/dev/null && python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1]))["chat"]["working"] else 1)' "$tmp/api-bob.json"; }
check "it works on the first"              until_true 30 working
code=$(api_as bob "/v1/chats/$id/messages" --max-time 60 -o "$tmp/crowd-second.json" -w '%{http_code}' -X POST \
  -H "Origin: https://app.$DOMAIN" -H 'Content-Type: application/json' --data-binary "$(json_obj text="And which branches?")")
check "the second is refused (409)"        test "$code" = 409
check "saying why"                         grep -qi "still answering" "$tmp/crowd-second.json"
wait "$!" 2>/dev/null; until_true 900 test -s "$tmp/crowd-6.secs"
check "the first is answered still"        bash -c 'grep -qiE "main\.go|page\.html|go\.mod|Dockerfile" <<<"$0"' "$(chat_done "$tmp/crowd-6.sse")"

echo "# a routine of the scout runs while bob talks to the scout"
local word=routine$RANDOM rpr
cat >> "$tmp/routines.yaml" <<YAML
- agent: scout
  name: crowd-moved
  on_push: {repo: app, branch: main}
  owner: bob
  task: Say only the word $word, nothing else. Use no tools.
YAML
rpr=$(propose_config crowd-moved "The scout's routine" "routines.yaml=$tmp/routines.yaml")
check "carol approves the routine"         test "$(review config carol "$rpr")" = 201
check "the approval check passes"          until_true 90 approval_is "$rpr" success
check "alice merges it"                    merges config alice "$rpr" carol
# Waits until the routine has seen main, so the next push is news to it.
sleep 90
id=$(cat "$tmp/crowd-5.chat")
w=crowd$RANDOM$RANDOM
ask_bg 7 carol "$id" "Say only the word $w, nothing else. Use no tools."
bid=$(chat_start bob todo/scout)
local bw=crowd$RANDOM$RANDOM
ask_bg 8 bob "$bid" "Say only the word $bw, nothing else. Use no tools."
printf 'Crowd.\n' > "$tmp/crowd.md"
check "a change lands on app's main meanwhile" to_main app CROWD.md "$tmp/crowd.md" "Crowd"
routine_post() { in_feed bob ns=todo "e['kind'] == 'post' and e['agent'] == 'todo/scout' and 'crowd-moved' in e['detail'] and '$word' in e['detail'].lower()"; }
check "the routine's answer is posted in todo's feed" until_true 600 routine_post
until_true 900 test -s "$tmp/crowd-8.secs"
until_true 900 test -s "$tmp/crowd-7.secs"
check "bob gets his word from the scout"   grep -qi "$bw" <<<"$(chat_done "$tmp/crowd-8.sse")"
check "carol hers"                         grep -qi "$w" <<<"$(chat_done "$tmp/crowd-7.sse")"
check "neither the routine's"              bash -c '! grep -qi "$0" "$1" "$2"' "$word" "$tmp/crowd-7.sse" "$tmp/crowd-8.sse"

echo "# two agents change one repo at once, for alice and for bob"
local before
before=$(last_pr app)
id=$(chat_start alice todo/coder)
ask_bg 9 alice "$id" "In the repo todo/app, propose a new file CROWD-A.md with the one line: by the coder, for alice. Only that file; use propose_patch now, do not ask back."
bid=$(chat_start bob todo/developer)
ask_bg 10 bob "$bid" "In the repo todo/app, propose a new file CROWD-B.md with the one line: by the developer, for bob. Only that file; use propose_patch now, do not ask back."
until_true 900 test -s "$tmp/crowd-9.secs"
until_true 900 test -s "$tmp/crowd-10.secs"
# files_of N: the files of todo/app's change N, one per line.
files_of() { git_api "" "$hp/app/changes/$1/files" | python3 -c 'import json,sys; [print(f["path"]) for f in json.load(sys.stdin) or []]'; }
# change_with FILE: a change of todo/app since this section holds FILE, and
# no CROWD file but it.
change_with() {
  local m files
  for m in $(changes_py app all 'print(" ".join(str(c["number"]) for c in cs if c["number"] > int(sys.argv[1])))' "$before"); do
    files=$(files_of "$m")
    grep -qx "$1" <<<"$files" || continue
    [ "$(grep -c '^CROWD-' <<<"$files")" = 1 ] && return 0
    echo "change $m holds: $(tr '\n' ' ' <<<"$files")"; return 1
  done
  return 1
}
check "alice's change holds CROWD-A.md alone" until_true 120 change_with CROWD-A.md
check "bob's holds CROWD-B.md alone"       until_true 120 change_with CROWD-B.md
[ $failed -eq 0 ] || for n in 9 10; do printf 'note  %s: %s\n' "$n" "$(chat_done "$tmp/crowd-$n.sse" 2>/dev/null | head -c 300 | tr '\n' ' ')"; done
nothing_running() { [ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT count(*) FROM agent_traces WHERE status = 'running'" 2>/dev/null)" = 0 ]; }
check "no turn is left running"            until_true 300 nothing_running
}
