# crud: every kind of thing a unit holds is made, read, changed and
# removed the way people do it (the Git server's API as alice, changes to
# config), and the test checks what the platform does about each: the
# unit's admins and members and the accounts in the Git server, who may talk to its agents in the app (garrison's,
# with crud's grants and routines), the
# deployer's stacks, datasets, secrets and hostnames, and the check
# garrison/files on what is pushed. No LLM. Sourced by
# smoke.sh, whose helpers it uses; the unit is crud.

# change_config NS APPROVER PATH=FILE|PATH=- ...: alice proposes these files of
# the unit's config in one pull request (- removes the file), APPROVER
# ("" for the local admin, a root admin) approves, and alice merges it once
# the approval check passes. cfg_pr is its number. Fails if a step does,
# leaving the pull request open.
change_config() {
  local ns=$1 approver=$2 cfg=$api/repos/$1/config branch st i
  shift 2
  branch="crud-$(date +%s%N | cut -c1-13)"
  [ "$(git_post alice "$cfg/commits" "$(files_json main "$branch" "Change ${*%%=*}" "$@")")" = 201 ] || { echo "cannot write $*: $(head -c 300 "$tmp/git-post.json")"; return 1; }
  cfg_pr=$(open_change alice "$cfg" "$branch" "Change config") || return 1
  [ "$(approve "$approver" "$cfg" "$cfg_pr")" = 201 ] || { echo "cannot approve #$cfg_pr: $(head -c 300 "$tmp/git-post.json")"; return 1; }
  for i in $(seq 60); do
    st=$(check_of "$cfg" "$cfg_pr" garrison/approval)
    case $st in success*) break ;; failure*) echo "approval: $st"; return 1 ;; esac
    sleep 2
  done
  for i in $(seq 10); do
    [ "$(merge_at alice "$cfg" "$cfg_pr")" = 200 ] && return 0
    sleep 2
  done
  echo "cannot merge #$cfg_pr ($st): $(head -c 300 "$tmp/git-post.json")"; return 1
}
# refused_by_check NS PATH=FILE...: the change fails the approval check; its
# pull request is closed again.
refused_by_check() {
  cfg_pr=
  change_config "$@" > "$tmp/refused.out" 2>&1 && { echo "passed the check"; return 1; }
  [ -n "$cfg_pr" ] && close_change "$api/repos/$1/config" "$cfg_pr"
  grep -q "^approval: failure" "$tmp/refused.out" || { cat "$tmp/refused.out"; return 1; }
}
# put_file NAME CONTENT: writes CONTENT (printf format) to $tmp/NAME and prints the path.
put_file() { printf -- "$2" > "$tmp/$1"; echo "$tmp/$1"; }

not() { ! "$@"; }
# the Git server
team_has() {   # team_has NS TEAM PERSON: PERSON is among the unit's TEAM (admins, members)
  git_api "" "$api/units/$1" | python3 -c 'import json,sys; sys.exit(0 if sys.argv[2] in (json.load(sys.stdin).get(sys.argv[1]) or []) else 1)' "$2" "$3"
}
can_push_to() { git_api "$1" "$api/repos/$2" | jval 'd["level"]' | grep -qx 'write\|admin'; }   # can_push_to PERSON NS/REPO
user_status() { git_api "" -o /dev/null -w '%{http_code}' "$api/accounts/$1"; }
locked() { [ "$(git_api "" "$api/accounts/$1" | jval 'd.get("locked")')" = True ]; }
unlocked() { [ "$(user_status "$1")" = 200 ] && ! locked "$1"; }
collaborator() { git_api "" "$api/repos/$1" | jval 'd.get("access",{}).get(sys.argv[2],"")' "$2" | grep -qx 'write\|admin'; }   # NS/REPO ACCOUNT
# the agents, in the app
talks_in() { [ "$(api_send "$1" GET "/v1/chats/agents?unit=$2")" = 200 ]; }         # PERSON UNIT: may talk to its agents
agent_says() { api_send alice GET "/v1/chats/agents?unit=$1" >/dev/null && grep -q "$2" "$tmp/api-alice.json"; }   # UNIT TEXT
# the deployer
stack_up() { app_up "$1"; }
claimed() { python3 -c 'import json,sys; sys.exit(0 if any(c["Hostname"]==sys.argv[2] for c in json.load(open(sys.argv[1]))) else 1)' /var/lib/garrison/deployer/claims.json "$1"; }
says() { req "$1" "https://$1.$DOMAIN/" | grep -q "$2"; }                            # HOST TEXT

section_crud() {
ns=crud
o=$api/units/$ns

echo "# a unit"
check "alice creates the unit crud"   test "$(make_unit crud "Made by the crud test")" = 200
first_admin() { git_api "" "$api/repos/$ns/config/raw/members.yaml" | python3 -c 'import sys,yaml; sys.exit(0 if (yaml.safe_load(sys.stdin) or {}).get("admins") == ["alice"] else 1)'; }
# The Git server tells the platform of a new unit; it sets it up at once,
# not at its loops' next tick.
check "within seconds it has its config, alice its first admin" until_true 15 first_admin
check "and alice is its admin"             until_true 15 team_has $ns admins alice
check "alice may talk to its agents in the app" until_true 60 talks_in alice $ns
check "but bob, not in it, may not"        not talks_in bob $ns
check "and garrison's operator, which bob may use too" has_agent garrison/operator bob
check "alice opens her dashboard"          until_true 60 home_login alice
check "whose feed says crud is set up"     in_feed_soon alice ns=$ns 20 "e['kind'] == 'unit' and e['actor'] == 'alice'"
see alice "/?ns=$ns" "The unit $ns is set up"
check "bob sees the unit"                  grep -q '"name":"crud"' <<<"$(git_api bob "$api/units")"
check "and reads its config"               test "$(git_api bob -o /dev/null -w '%{http_code}' "$api/repos/$ns/config/raw/members.yaml")" = 200
check "bob cannot change the unit"         test "$(git_api bob -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"admins":["bob"],"members":[]}' "$o")" = 403
check "nor can alice: its people are in members.yaml" test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"admins":["alice","bob"],"members":[]}' "$o")" = 403

echo "# its people"
check "nobody changes members.yaml without a change" test "$(git_post alice "$api/repos/$ns/config/commits" "$(files_json main main direct members.yaml="$(put_file m0 'admins: [alice]\nmembers: [bob]\n')")")" = 403
check "bob may not push to its repos yet"  not can_push_to bob crud/config
check "alice adds bob as a member"         change_config $ns "" members.yaml="$(put_file m1 'admins: [alice]\nmembers: [bob]\n')"
check "he joins its members"               until_true 120 team_has $ns members bob
pushes() { can_push_to bob crud/config; }
check "and may push to its repos"          until_true 60 pushes
check "he may talk to its agents now"      until_true 120 talks_in bob $ns
check "alice makes him an admin"           change_config $ns "" members.yaml="$(put_file m2 'admins: [alice, bob]\nmembers: []\n')"
check "he joins its admins"                until_true 120 team_has $ns admins bob
not_member() { ! team_has $ns members bob; }
check "and leaves its members"             until_true 60 not_member
check "members.yaml naming nobody as admin fails the check" refused_by_check $ns "" members.yaml="$(put_file m3 'admins: []\nmembers: [bob]\n')"
check "alice removes him"                  change_config $ns "" members.yaml="$(put_file m4 'admins: [alice]\nmembers: []\n')"
not_admin() { ! team_has $ns admins bob; }
check "he leaves its admins"               until_true 120 not_admin
no_push() { ! can_push_to bob crud/config; }
check "and may no longer push"             until_true 60 no_push
no_talk() { ! talks_in bob $ns; }
check "nor talk to its agents"             until_true 120 no_talk
check "alice is still its admin"           team_has $ns admins alice

echo "# a repo"
check "alice makes the repo notes"         test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{}' "$api/repos/$ns/notes")" = 201
check "bob reads it"                       test "$(git_api bob -o /dev/null -w '%{http_code}' "$api/repos/$ns/notes")" = 200
check "but cannot push to it"              not can_push_to bob crud/notes
check "alice makes it private"             test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"private":true}' "$api/repos/$ns/notes")" = 200
check "bob no longer sees it"              test "$(git_api bob -o /dev/null -w '%{http_code}' "$api/repos/$ns/notes")" = 404
check "alice makes it public again"        test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"private":false}' "$api/repos/$ns/notes")" = 200
check "bob sees it again"                  test "$(git_api bob -o /dev/null -w '%{http_code}' "$api/repos/$ns/notes")" = 200
check "alice makes the repo scratch"       test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{}' "$api/repos/$ns/scratch")" = 201
check "bob cannot delete it"               test "$(git_api bob -o /dev/null -w '%{http_code}' -X DELETE "$api/repos/$ns/scratch")" = 403
check "alice deletes it"                   test "$(git_api alice -o /dev/null -w '%{http_code}' -X DELETE "$api/repos/$ns/scratch")" = 204
check "it is gone"                         test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/$ns/scratch")" = 404

echo "# main of a repo, alone and with others"
notes=$api/repos/$ns/notes
# put_main NAME: alice writes the file NAME onto notes' main directly; prints the status.
put_main() { git_post alice "$notes/commits" '{"branch":"main","message":"'"$1"'","files":[{"path":"'"$1"'.txt","content":"bm90ZQo="}]}'; }
# The first commit of an empty repo goes there; from the members sync's next
# round on, main changes only by changes, for one person too.
put_main alone >/dev/null
refused_main() { [ "$(put_main "direct-$(date +%s%N)")" != 201 ]; }
check "alone in crud, alice cannot push to notes' main" until_true 90 refused_main
printf 'note\n' > "$tmp/alone.txt"
check "she proposes, and it is merged by itself, unapproved" green_main "$notes" "Alone" "mine.txt=$tmp/alone.txt"
check "alice adds bob as a member"         change_config $ns "" members.yaml="$(put_file m5 'admins: [alice]\nmembers: [bob]\n')"
# A new unit starts with the human in the loop off: its main takes changes
# without approvals, with two people too. Once it is on, it takes only
# changes another of them approved.
starts_off() { git_api "" -f "$api/repos/$ns/config/raw/autonomy.yaml" | grep -q '^decide: agents'; }
check "crud started with the human in the loop off" starts_off
sleep 20 # the members sync's next round, which would ask for approvals if it should
check "so with two people, a change still needs no approval" green_main "$notes" "Two" "two.txt=$tmp/alone.txt"
check "alice turns the human in the loop on, on crud's page" human_on $ns
asks_approval() { git_api "" "$notes" | python3 -c 'import json,sys; sys.exit(0 if any(r["branch"]=="main" and r["approvals"]==1 for r in json.load(sys.stdin).get("rules") or []) else 1)'; }
check "with two people, main now asks for an approval" until_true 60 asks_approval
check "alice proposes a change instead"    test "$(git_post alice "$notes/commits" '{"branch":"main","new_branch":"tidy","message":"Tidy","files":[{"path":"tidy.txt","content":"bm90ZQo="}]}')" = 201
npr=$(open_change alice "$notes" tidy Tidy)
nmerge() { merge_at alice "$notes" "$npr"; }
check "she cannot merge it unapproved"     test "$(nmerge)" != 200
check "nor approve it herself"             test "$(approve alice "$notes" "$npr")" != 201 -o "$(nmerge)" != 200
check "bob approves it"                    test "$(approve bob "$notes" "$npr")" = 201
check "then alice merges it"               test "$(nmerge)" = 200
check "the merge deletes its branch"        no_branch "$notes" "tidy"
check "other branches stay free"           test "$(git_post alice "$notes/commits" '{"branch":"main","new_branch":"more","message":"more","files":[{"path":"more.txt","content":"bm90ZQo="}]}')" = 201
check "alice removes bob again"            change_config $ns "" members.yaml="$(put_file m6 'admins: [alice]\nmembers: []\n')"
unapproved() { ! asks_approval; }
check "alone again, nobody has to approve" until_true 60 unapproved

echo "# every push is checked: a file Garrison cannot read is never merged (garrison/files)"
# on_branch BRANCH NEW PATH CONTENT: alice commits PATH to BRANCH of notes
# (made from main when NEW is 1); prints the status.
on_branch() {
  local body
  body=$(python3 -c 'import base64,json,sys; b,new,p,c=sys.argv[1:]
d={"message":"Write "+p,"files":[{"path":p,"content":base64.b64encode(c.encode()).decode()}]}
d.update({"branch":"main","new_branch":b} if new=="1" else {"branch":b})
print(json.dumps(d))' "$@")
  git_post alice "$notes/commits" "$body"
}
mark=$(feed_mark alice ns=$ns)
check "alice pushes a broken YAML file"    test "$(on_branch broken 1 deploy.yaml $'replicas: [1\n')" = 201
bpr=$(open_change alice "$notes" broken "Deploy settings")
files_state() { check_of "$notes" "$bpr" garrison/files; }
check "the check names the file and line"  grep -q '^failure deploy.yaml: not valid YAML: line' <<<"$(files_state)"
check "its change cannot be merged"        test "$(merge_at alice "$notes" "$bpr")" = 409
check "and says why"                       grep -q 'garrison/files failed' "$tmp/git-post.json"
told() { echo "e['kind'] == 'files-check' and e['status'] == 'refused' and 'deploy.yaml' in e['title']"; }
check "the unit's feed tells it"           await_event alice ns=$ns 60 "$(told)" "$mark"
head_sha=$(git_api "" "$notes/changes/$bpr" | jval 'd["head_sha"]')
check "nobody passes it by hand"           test "$(git_post alice "$notes/checks/$head_sha" '{"context":"garrison/files","state":"success"}')" = 403
check "alice fixes the file"               test "$(on_branch broken 0 deploy.yaml $'replicas: [1]\n')" = 201
check "the check passes"                   grep -q '^success' <<<"$(files_state)"
close_change "$notes" "$bpr"

echo "# an agent"
# The agents are garrison's: alice, a root admin, adds one there, and crud
# gives it rights and a routine in its own config.
agent_yaml() { put_file "$1" "description: $2\ntools: [list_stacks, read_file]\n${3:-}"; }
prompt=$(put_file prompt.md 'You help with the notes of a unit.\n')
check "an agent without its prompt fails the check" refused_by_check garrison "" agents/helper/agent.yaml="$(agent_yaml a0 'Helps with notes')"
check "alice adds the agent helper to garrison" change_config garrison "" agents/helper/agent.yaml="$(agent_yaml a1 'Helps with notes')" agents/helper/prompt.md="$prompt"
check "the app offers it, in crud"         until_true 120 has_agent $ns/helper alice
check "alice changes its description"      change_config garrison "" agents/helper/agent.yaml="$(agent_yaml a2 'Helps with the notes, now')"
check "the app shows the new one"          until_true 120 agent_says $ns 'Helps with the notes, now'
check "an agent folder in crud fails the check" refused_by_check $ns "" agents/helper/agent.yaml="$(agent_yaml a3 'Mine')" agents/helper/prompt.md="$prompt"
check "it says agents are garrison's"      grep -q "agents are defined in garrison/config only" "$tmp/refused.out"
check "a grant on config fails the check"  refused_by_check $ns "" grants.yaml="$(put_file g3 '- { agent: helper, repo: config, level: propose }\n')"
check "a grant for an agent garrison lacks fails" refused_by_check $ns "" grants.yaml="$(put_file g0 '- { agent: nobody, repo: notes, level: propose }\n')"
check "alice grants it notes in crud"      change_config $ns "" grants.yaml="$(put_file g4 '- { agent: helper, repo: notes, level: propose }\n')"
account() { [ "$(user_status agent-$ns-helper)" = 200 ] && unlocked agent-$ns-helper; }
check "it gets an account of its own in crud" until_true 120 account
check "which may write to notes"           until_true 60 collaborator $ns/notes agent-$ns-helper
check "and to nothing else"                not collaborator crud/config agent-crud-helper
check "alice makes notes private"          test "$(git_api alice -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"private":true}' "$api/repos/$ns/notes")" = 200
# In crud the helper now works on a private repo: it may reach the
# registries, no more.
check "alice lets the helper reach the whole internet" change_config garrison "" agents/helper/agent.yaml="$(agent_yaml a6 'Helps with the notes, now' 'internet: all\n')"
check "then crud's grant on the private repo fails the check" \
  refused_by_check $ns "" grants.yaml="$(put_file g6 '# notes\n- { agent: helper, repo: notes, level: propose }\n')"
check "it says the registries are the most" grep -q "internet: packages), no more" "$tmp/refused.out"
check "the package registries it may reach" change_config garrison "" agents/helper/agent.yaml="$(agent_yaml a7 'Helps with the notes, now' 'internet: packages\n')"
check "a routine every five minutes fails the check" \
  refused_by_check $ns "" routines.yaml="$(put_file r8 '- { agent: helper, name: often, schedule: "*/5 * * * *", owner: alice, task: Look. }\n')"
check "it says how often it may run"       grep -q "runs more often than every 10m" "$tmp/refused.out"
check "a routine at 6:30 every morning passes" change_config $ns "" routines.yaml="$(put_file r9 '- { agent: helper, name: morning, schedule: "30 6 * * *", owner: alice, task: Sum up the notes. }\n')"
# The agent service keeps when it saw it in Postgres, so a restart does not
# forget a run that is due.
kept() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT last IS NOT NULL FROM routine_state WHERE key = '$ns/helper/morning'" | grep -qx t; }
check "the agent service keeps its state"  until_true 150 kept
git_api alice -o /dev/null -X PUT -H 'Content-Type: application/json' -d '{"private":false}' "$api/repos/$ns/notes"
check "alice takes its grant and routine away" change_config $ns "" grants.yaml=- routines.yaml=-
no_collab() { ! collaborator $ns/notes agent-$ns-helper; }
check "its account may no longer write"    until_true 120 no_collab
check "and is locked"                      until_true 60 locked agent-$ns-helper
check "alice removes the agent from garrison" change_config garrison "" agents/helper/agent.yaml=- agents/helper/prompt.md=-
gone_agent() { ! has_agent $ns/helper alice; }
check "the app no longer offers it"        until_true 120 gone_agent
check "the operator stays"                 has_agent garrison/operator bob

echo "# an app"
stack_yaml() { put_file "$1" "entrypoint: web\nservices:\n  web:\n    image: traefik/whoami:v1.11\n    port: 80\n    env: { WHOAMI_NAME: $2 }\n    secrets: [token]\n    volumes: { data: { dataset: data, size: $3, path: /data } }\nenvironments:\n  main: {}\n"; }
ds=garrison/ns/$ns/stacks/web
check "a stack that does not parse fails the check" refused_by_check $ns "" stacks/web.yaml="$(put_file s0 'entrypoint: web\n')"
check "alice adds the app web"             change_config $ns "" stacks/web.yaml="$(stack_yaml s1 first 1Gi)"
check "the deployer deploys it"            until_true 300 applied_app $ns/web@main
check "it answers at web.<unit>.<domain>" until_true 120 says web.$ns 'Name: first'
check "it claims its hostname"             claimed web.$ns
check "with a dataset of its own"          test "$(zfs get -H -o value refquota $ds/web.$ns.data)" = 1G
check "and a generated secret"             app_secret web.$ns token
check "alice changes its setting and size" change_config $ns "" stacks/web.yaml="$(stack_yaml s2 second 2Gi)"
check "it is deployed again"               until_true 300 says web.$ns 'Name: second'
check "its dataset grows"                  until_true 60 bash -c '[ "$(zfs get -H -o value refquota '$ds'/web.'$ns'.data)" = 2G ]'
check "its data was snapshotted first"     bash -c "zfs list -H -t snapshot -o name -d 1 $ds | grep -q '@deploy-'"
# What an app reaches: the internet and Garrison's addresses, not the home
# (here the tests' network, whose router answers DNS) nor the machine, but
# for what a root admin allows it (network/home.yaml in garrison's config).
machine=$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')
router=${machine%.*}.1
# app_opens HOST PORT: whether a pod of the app, web in crud, connects, once
# the rules hold for it, which takes two seconds; an app's own pods wait for
# that before its code starts (render.WaitForRules).
app_opens() {
  kubectl --namespace "$(app_ns web.$ns)" run "probe-$RANDOM" --rm -i --quiet --restart=Never --image=busybox:1.38 \
    --overrides='{"spec":{"automountServiceAccountToken":false}}' -- sh -c 'sleep 4; nc -z -w 4 "$0" "$1"' "$1" "$2" >/dev/null 2>&1
}
check "the app reaches the internet"       until_true 60 app_opens example.com 443
check "and Garrison's addresses"           until_true 60 app_opens "git.garrison.$DOMAIN" 443
waited() { kubectl --namespace "$(app_ns web.$ns)" get pods -l garrison.app=web -o json | python3 -c '
import json,sys
s=[c["state"]["terminated"]["exitCode"] for p in json.load(sys.stdin)["items"] for c in p["status"].get("initContainerStatuses",[]) if c["name"]=="rules" and "terminated" in c["state"]]
sys.exit(0 if s and not any(s) else 1)'; }
check "its code waited for the rules"      until_true 60 waited
no_giving_up() { [ -z "$(kubectl --namespace "$(app_ns web.$ns)" logs deployment/web --container rules)" ]; }
check "which held by then"                 no_giving_up
check "but no device of the home"          not app_opens "$router" 53
check "nor the machine's Kubernetes"       not app_opens "$machine" 6443
check "nor its Talos"                      not app_opens "$machine" 50000
home_yaml() { put_file "$1" "home:\n  - app: crud/web\n    to: [$2]\n    why: The test asks the router for names\n"; }
check "crud cannot allow it to itself: the file is garrison's" test "$(git_post bob "$api/repos/garrison/config/commits" "$(files_json main home-bob "Allow" "network/home.yaml=$(home_yaml h0 "\"$router:53\"")")")" != 201
check "the whole internet is no device"    refused_by_check garrison "" network/home.yaml="$(home_yaml h1 0.0.0.0/0)"
check "a root admin allows it the router's DNS" change_config garrison "" network/home.yaml="$(home_yaml h2 "\"$router:53\"")"
check "then it reaches that, without a deploy" until_true 120 app_opens "$router" 53
check "and still not the machine"          not app_opens "$machine" 6443
check "a range with the machine in it"     change_config garrison "" network/home.yaml="$(home_yaml h3 "${machine%.*}.0/24")"
sleep 30
check "leaves the machine out"             not app_opens "$machine" 6443
check "taken back"                         change_config garrison "" network/home.yaml=-
closed_again() { ! app_opens "$router" 53; }
check "it reaches the home no more"        until_true 120 closed_again
check "a restore of an app that does not exist fails the check" refused_by_check $ns "" restores/nothing.yaml="$(put_file r0 'stack: nothing\nsnapshot: deploy-1\n')"
check "alice removes the app"              change_config $ns "" stacks/web.yaml=-
down() { ! stack_up web.$ns; }
check "the deployer takes it down"         until_true 180 down
unrecorded() { ! applied_app crud/web@main; }
check "it is no longer recorded"           until_true 60 unrecorded
released() { ! claimed web.$ns; }
check "its hostname is free again"         until_true 60 released
check "its data is kept"                   zfs list $ds/web.$ns.data
check "and its secret"                     app_secret web.$ns token

echo "# changes that conflict"
# Three proposals on the same file, each from main as it was: A adds one
# entry, B another, C the same as A. Once A is merged, B conflicts with
# main and C has nothing left to do. The gateway makes B again on main, as
# its author, with both entries, and closes C, saying why (conflicts.go).
cfg=$api/repos/$ns/config
# propose_publish FILE TITLE: alice proposes publishes.yaml as FILE, from
# main, on a branch of the gateway's kind (change/); prints the change.
propose_publish() {
  local branch=change/alice-$(date +%s%N | cut -c1-13)
  [ "$(git_post alice "$cfg/commits" "$(files_json main "$branch" "$2" "publishes.yaml=$1")")" = 201 ] &&
    open_change alice "$cfg" "$branch" "$2"
}
pa=$(propose_publish "$(put_file pa '- releases: one\n  to: [lab]\n')" "Publish one")
pb=$(propose_publish "$(put_file pb '- releases: two\n  to: [lab]\n')" "Publish two")
pc=$(propose_publish "$(put_file pc '- releases: one\n  to: [lab]\n')" "Publish one again")
check "three changes of publishes.yaml, side by side" test -n "$pa" -a -n "$pb" -a -n "$pc"
pr_state() { git_api "" "$cfg/changes/$1" | jval 'd["state"]'; }
approved_check() { check_of "$cfg" "$1" garrison/approval | grep -q '^success'; }
config_merged() { merged_now alice "$cfg" "$1"; }
check "the admin approves the first"       test "$(approve "" "$cfg" "$pa")" = 201
check "its check passes"                   until_true 90 approved_check "$pa"
check "alice merges it"                    until_true 60 config_merged "$pa"
closed() { [ "$(pr_state "$1")" = closed ]; }
check "the copy of it is closed"           until_true 180 closed "$pc"
says_already() { comments_of "$cfg" "$pc" | grep -q "already on main"; }
check "saying its change is already on main" says_already
check "the other is closed too"            until_true 300 closed "$pb"
newer=$(comments_of "$cfg" "$pb" | python3 -c 'import json,re,sys
for c in json.load(sys.stdin):
    m=re.search(r"Replaced by Garrison with [^#]+#(\d+)", c["body"])
    if m: print(m.group(1)); break')
check "replaced by a change made again on main" test -n "$newer"
same_author() { git_api "" "$cfg/changes/${newer:-0}" | python3 -c 'import json,sys; p=json.load(sys.stdin); sys.exit(0 if p["author"] == "alice" and p["title"] == "Publish two" and not p["status"].get("conflicts") else 1)'; }
check "by alice, with the same title, and it merges" until_true 30 same_author
both() { git_api "" "$cfg/changes/${newer:-0}/diff" | grep -q '^+- releases: two' && git_api "" "$cfg/raw/publishes.yaml?ref=$(git_api "" "$cfg/changes/${newer:-0}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["head_sha"])')" | grep -q 'releases: one'; }
check "holding both entries"               both
check "the feed says what became of them"  in_feed_soon alice ns=$ns 30 "e['kind'] == 'conflict' and e['status'] == 'ok' and 'replaced' in e['title']"
close_change "$cfg" "${newer:-0}"

echo "# taking the unit away"
check "alice adds the app keep"            change_config $ns "" stacks/keep.yaml="$(stack_yaml k1 kept 1Gi)"
check "it is deployed"                     until_true 300 says keep.$ns 'Name: kept'
check "and an agent with a grant there"    change_config $ns "" grants.yaml="$(put_file k2 '- { agent: operator, repo: notes, level: propose }\n')"
keeper() { [ "$(user_status agent-$ns-operator)" = 200 ] && unlocked agent-$ns-operator; }
check "with its account"                   until_true 120 keeper
check "bob cannot delete the unit"    test "$(git_api bob -o /dev/null -w '%{http_code}' -X DELETE "$o")" = 403
del_repos() { local r; for r in notes config; do [ "$(git_api alice -o /dev/null -w '%{http_code}' -X DELETE "$api/repos/$ns/$r")" = 204 ] || return 1; done; }
check "alice deletes its repos"            del_repos
# The gateway makes a unit's config again while the unit is there: then once more.
del_unit() {
  [ "$(git_api "" -o /dev/null -w '%{http_code}' -X DELETE "$o")" = 204 ] && return 0
  del_repos || git_api alice -o /dev/null -X DELETE "$api/repos/$ns/config"
  return 1
}
check "and the platform the unit, for her" until_true 60 del_unit
check "it is gone"                         test "$(git_api "" -o /dev/null -w '%{http_code}' "$o")" = 404
keep_down() { ! stack_up keep.$ns; }
check "the deployer takes its app down"    until_true 180 keep_down
keep_free() { ! claimed keep.$ns; }
check "and frees its hostname"             until_true 60 keep_free
check "its data is kept"                   zfs list garrison/ns/$ns/stacks/keep/keep.$ns.data
check "the agents' accounts there are locked" until_true 120 locked agent-$ns-operator

echo "# the unit made again"
check "alice makes crud again"             test "$(make_unit crud "Made by the crud test")" = 200
check "it gets a fresh config"             until_true 180 first_admin
check "without the old grants"             test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/$ns/config/files/grants.yaml")" = 404
check "the old agent's account stays locked" locked agent-$ns-operator
check "the old app is not back"            not stack_up keep.$ns
}
