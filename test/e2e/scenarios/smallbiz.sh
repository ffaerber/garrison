# shellcheck shell=bash
# smallbiz: a small business whose daily work is data, not code. alice
# runs a bakery: its prices and opening hours are files in bakery/menu.
# bob works at its counter, a member. With the human in the loop on, bob
# asks the coder to change a price: the change is his, holds only that
# price, and waits for alice; bob cannot merge it himself. Merged, the
# agents answer a customer's question from the new prices and the hours.
# When bob leaves, he can no longer talk to the bakery's agents. From the
# fixture team.
section_smallbiz() {
talk_setup || return 0
local ns=bakery cfg n answer before
cfg=$api/repos/$ns/config
hp=$api/repos/$ns

echo "# alice's bakery, its menu in a repo"
check "alice makes the unit bakery"        test "$(make_unit $ns "Our bakery: bread and cakes, one shop")" = 200
has_config() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$cfg/raw/members.yaml?ref=main")" = 200 ]; }
check "it has its config"                  until_true 120 has_config
mkdir -p "$tmp/menu"
cat > "$tmp/menu/prices.csv" <<'CSV'
item,price_eur
Sourdough loaf,4.50
Croissant,1.80
Rye bread,3.90
Apple cake slice,2.60
CSV
cat > "$tmp/menu/hours.md" <<'MD'
# Opening hours

- Monday to Friday: 7:00 to 18:00
- Saturday: 7:00 to 14:00
- Sunday: 8:00 to 12:00
MD
printf '# The bakery menu\n\nprices.csv holds what we sell and its price in euros; hours.md when the shop is open.\n' > "$tmp/menu/README.md"
check "alice pushes bakery/menu"           installer/push-repo.sh --update $ns/menu "$tmp/menu"

echo "# bob joins as a member; alice turns the human in the loop on"
# with_people PATH=FILE...: alice's change to bakery's config, approved
# by the platform (alice is its only admin, and nobody approves their own),
# merged once the approval check passed.
with_people() {
  local branch=people-$(date +%s%N | cut -c1-13) pr st i
  [ "$(git_post alice "$cfg/commits" "$(files_json main "$branch" "Change the people" "$@")")" = 201 ] || return 1
  pr=$(open_change alice "$cfg" "$branch" "Change the people") || return 1
  [ "$(approve "" "$cfg" "$pr")" = 201 ] || return 1
  for i in $(seq 60); do
    st=$(check_of "$cfg" "$pr" garrison/approval)
    case $st in success*) break ;; failure*) echo "approval: $st"; return 1 ;; esac
    sleep 2
  done
  for i in $(seq 10); do [ "$(merge_at alice "$cfg" "$pr")" = 200 ] && return 0; sleep 2; done
  return 1
}
printf 'admins: [alice]\nmembers: [bob]\n' > "$tmp/bakery-m1.yaml"
check "alice adds bob as a member"         with_people "members.yaml=$tmp/bakery-m1.yaml"
talks() { [ "$(api_send "$1" GET "/v1/chats/agents?unit=$ns")" = 200 ]; }
bob_talks() { talks bob; }
check "bob may talk to the bakery's agents" until_true 180 bob_talks
check "alice turns the human in the loop on" test "$(api_send alice POST "/v1/units/$ns/decide" '{"decide":"people"}')" = 200
people_decide() { local f; f=$(git_api "" -f "$cfg/raw/autonomy.yaml") && grep -q '^decide: people' <<<"$f"; }
check "people decide now"                  until_true 60 people_decide

echo "# bob changes a price through the coder; it waits for alice"
before=$(last_pr menu)
answer=$(ask_agent $ns bob "The croissant costs 2.10 euros from today. Change its price in bakery/menu, and nothing else." coder)
n=$(newest_pr menu bob "$before")
if [ -z "$n" ]; then
  printf 'retry the coder proposed nothing; it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
  answer=$(ask_agent $ns bob "Please propose the change now: in prices.csv of bakery/menu the line Croissant,1.80 becomes Croissant,2.10." coder)
  n=$(newest_pr menu bob "$before")
fi
check "the coder proposes it, as bob"      test -n "$n"
new_prices=$(git_api "" "$hp/menu/raw/prices.csv?ref=$(head_sha menu "${n:-0}")")
check "the croissant costs 2.10 in it"     grep -qx 'Croissant,2.10\?' <<<"$new_prices"
check "and every other price is as it was" test "$(grep -v Croissant <<<"$new_prices")" = "$(grep -v Croissant "$tmp/menu/prices.csv")"
check "it waits, open"                     test "$(git_api "" "$hp/menu/changes/${n:-0}" | jval 'd["state"]')" = open
check "bob cannot merge it himself"        test "$(merge menu bob "${n:-0}")" != 200
check "alice approves it"                  test "$(review menu alice "${n:-0}")" = 201
check "and merges it"                      merges menu alice "${n:-0}" alice
on_main() { git_api "" "$hp/menu/raw/prices.csv?ref=main" | grep -qx 'Croissant,2.10\?'; }
check "main has the new price"             until_true 60 on_main

echo "# a customer's question, answered from the menu"
answer=$(ask_agent $ns alice "A customer asks: what does a croissant cost, and when are you open on Sunday? Answer from bakery/menu, in one or two sentences." coder)
printf 'note  it said: %s\n' "$(head -c 300 <<<"$answer" | tr '\n' ' ')"
check "it gives the new price"             grep -qE '2[.,]10?\b' <<<"$answer"
check "not the old one"                    bash -c '! grep -qE "1[.,]80" <<<"$0"' "$answer"
check "and the Sunday hours"               grep -qE '8(:00)?.{1,12}12(:00)?' <<<"$answer"

echo "# bob leaves the bakery"
printf 'admins: [alice]\nmembers: []\n' > "$tmp/bakery-m2.yaml"
check "alice removes bob"                  with_people "members.yaml=$tmp/bakery-m2.yaml"
bob_gone() { ! bob_talks; }
check "he can no longer talk to its agents" until_true 180 bob_gone
}
