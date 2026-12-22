# shellcheck shell=bash
# leaving: alice removes bob; the desk takes his request; a private repo; an agent that may only read.
section_leaving() {
talk_setup || return 0
echo "# alice removes bob"
since=$(last_pr config)
answer=$(ask_agent todo alice "Remove bob from the unit todo.")
rpr=$(newest_pr config alice "$since")
if [ -z "$rpr" ]; then
  printf 'retry the agent opened no pull request; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent todo alice "Please propose the change to members.yaml in todo/config now, without bob.")
  rpr=$(newest_pr config alice "$since")
fi
check "the agent proposes it, as alice"    test -n "$rpr"
check "it removes bob and keeps the rest"  grep -q "^admins=alice,carol members=$" <<<"$(roster "$(head_sha config "$rpr")")"
check "carol approves it"                  test "$(review config carol "$rpr")" = 201
check "the approval check passes"          until_true 90 approval_is "$rpr" success
check "alice merges it"                    test "$(merge config alice "$rpr")" = 200
gone_from_members() { ! team_has members bob; }
check "bob leaves the members"             until_true 90 gone_from_members
check "bob may no longer push"             until_true 60 cannot_push bob
check "bob can still read everything"      test "$(git_api bob -o /dev/null -w '%{http_code}' "$hp/app")" = 200

# The app follows the members within a minute.
no_talk() { [ "$(api_send bob GET "/v1/chats/agents?unit=todo")" = 404 ]; }
check "bob may no longer talk to todo's agents" until_true 120 no_talk

echo "# bob, no longer in todo, asks the desk for a change, in a chat of his own"
# The desk works there in no unit, but a change to todo's repo goes
# with the grant todo gives it.
since=$(last_pr app)
answer=$(ask_app garrison bob "In the repo app of the unit todo, propose a new file IDEAS.md with the line: Dark mode, please. Title: An idea from bob. Read nothing else." desk)
opr=$(newest_pr app agent-todo-desk "$since")
if [ -z "$opr" ]; then
  printf 'retry the agent opened no pull request; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_app garrison bob "Please propose that IDEAS.md for todo/app now with propose_change: unit todo, repo app, path IDEAS.md, content: Dark mode, please." desk)
  opr=$(newest_pr app agent-todo-desk "$since")
fi
check "the desk proposes it with its own account" test -n "$opr"
check "it says for whom"                   grep -q 'Asked by bob (not in todo) through todo/desk' <<<"$(git_api "" "$hp/app/changes/${opr:-0}")"
check "on a branch of the desk's"          grep -q '"head":"agent/desk/bob-' <<<"$(git_api "" "$hp/app/changes/${opr:-0}")"
[ -n "$opr" ] && git_api alice -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$hp/app/changes/$opr"

echo "# a private repo has a private agent"
check "alice makes a private repo secret"  test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"private":true}' "$api/repos/todo/secret")" = 201
# Something to read, which only its reader can say; at once, as main is
# protected within a minute, and then changes only by a merge.
word=kept$RANDOM$RANDOM
echo "$word" > "$tmp/secret-readme"
check "with a README"                      test "$(git_post alice "$hp/secret/commits" "$(files_json main main "Add a README" "README.md=$tmp/secret-readme")")" = 201
check "carol's feed shows it"              in_feed_soon carol ns=todo 60 "e['kind'] == 'repo-created' and e['repo'] == 'secret'"
# The dashboard asks the Git server again after at most 20 seconds.
sleep 21
check "bob's, out of todo, does not"       not_in_feed bob ns=todo "e['kind'] == 'repo-created' and e['repo'] == 'secret'"
printf 'description: Knows a unit'"'"'s repo secret\ntools: [read_file]\n' > "$tmp/keeper.yaml"
printf 'You answer questions about the unit'"'"'s repo secret, reading its files.\n' > "$tmp/keeper.md"
kpr=$(REPO=$gc propose_config keeper "Add the keeper" "agents/keeper/agent.yaml=$tmp/keeper.yaml" "agents/keeper/prompt.md=$tmp/keeper.md")
check "a root admin approves the keeper, alice merges it" lands "$kpr"
# A grant on the private repo makes the keeper, as it works in todo, todo's
# people's only.
printf -- '- {agent: keeper, repo: secret, level: propose}\n' >> "$tmp/grants.yaml"
kgr=$(propose_config keeper-grant "The keeper may propose in secret" "grants.yaml=$tmp/grants.yaml")
check "carol approves its grant in todo"   test "$(review config carol "$kgr")" = 201
check "the approval check passes"          until_true 90 approval_is "$kgr" success
check "alice merges it"                    test "$(merge config alice "$kgr")" = 200
check "the app offers carol the keeper in todo" until_true 120 has_agent todo/keeper carol
answer=$(ask_agent todo carol "Read README.md of the repo secret of the unit todo and tell me its first line." keeper)
check "it answers carol, in her chat with it" grep -q "$word" <<<"$answer"
git_api "" -o /dev/null -X DELETE "$hp/secret"

echo "# alice adds an agent that may only read"
check "todo has no agents of its own; the operator is garrison's" \
  bash -c '[ "$0" = 404 ] && [ "$1" = 200 ] || { echo "todo: $0, garrison: $1"; false; }' "$(git_api "" -o /dev/null -w '%{http_code}' "$hp/config/raw/agents/operator/prompt.md?ref=main")" "$(git_api "" -o /dev/null -w '%{http_code}' "$gc/raw/agents/operator/prompt.md?ref=main")"
reader() { add_agent "$1" reader "$2" "Reads the unit's repos" "You read files of the unit's repos and explain them."; }
bad=$(reader reader-bad 'read_file, rm_rf')
check "an agent with a tool that does not exist fails the check" until_true 90 gc_approval_is "$bad" failure
check "the check names the tool"           grep -q 'rm_rf' <<<"$(gc_approval "$bad")"
git_api alice -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$gc/changes/$bad"
good=$(reader reader read_file)
check "a root admin approves the reader, alice merges it" lands "$good"
check "the app offers the reader in todo"  until_true 120 has_agent todo/reader alice
own=$(REPO=$hp/config propose_config own-agent "An agent of todo's own" "agents/mine/agent.yaml=$tmp/keeper.yaml" "agents/mine/prompt.md=$tmp/keeper.md")
check "an agent folder in todo fails the check" until_true 90 approval_is "$own" failure
check "the check says agents are garrison's" grep -q 'agents are defined in garrison/config only' <<<"$(approval "$own")"
git_api alice -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$hp/config/changes/$own"
since=$(last_pr app)
answer=$(ask_agent todo alice "Propose a change to the repo app: add a file reader.txt containing hello. Title: Reader test." reader)
check "the reader answers"                 test -n "$answer"
check "it cannot propose a change"         test -z "$(newest_pr app alice "$since")"

}
