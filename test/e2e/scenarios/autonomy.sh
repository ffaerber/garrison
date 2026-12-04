# shellcheck shell=bash
# autonomy: the human in the loop, played in the browser (docs/stories.md,
# S9 and S4; test/ui/autonomy.py). alice's new unit deals starts with it off:
# the operator builds a page and merges it itself; members still wait for
# her, and she merges them in the dashboard's window. She turns it on; bob's
# change through the coder then waits until she approves and merges it in
# the window. Turning it off again is a change carol approves. From the
# fixture team.
section_autonomy() {
talk_setup || return 0

echo "# alice's new unit deals"
code=$(gitea_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"username":"deals","visibility":"limited","description":"deals: Frostmore freeze dryer deals"}' "$api/orgs")
check "alice makes the unit deals"         test "$code" = 201
has_config() { [ "$(gitea_api "" -o /dev/null -w '%{http_code}' "$api/repos/deals/config/raw/members.yaml?ref=main")" = 200 ]; }
check "it has its config"                  until_true 120 has_config
# decides WHO: autonomy.yaml of deals says WHO decides (agents or people).
decides() { local f; f=$(gitea_api "" -f "$api/repos/deals/config/raw/autonomy.yaml") && grep -q "^decide: $1" <<<"$f"; }
check "with the human in the loop off"     decides agents
deals_channel() { channel_of deals alice >/dev/null; }
check "and its channel"                    until_true 120 deals_channel

ui_run autonomy

echo "# after the browser: what Git and the cluster say"
page_up() { local a; a=$(garrison applied) && grep -q "^app deals/[a-z0-9-]*@main " <<<"$a"; }
check "the deployer runs deals' page"      page_up
# A member has no switch on the page, nor through the form's address.
check "bob signs in to the dashboard"      until_true 60 home_login bob
bob_switch() { web -b "$tmp/home-bob.jar" -o /dev/null -w '%{http_code}' -H "Origin: https://$DOMAIN" --data-urlencode decide=people "https://$DOMAIN/u/deals/decide"; }
check "bob, a member, cannot turn it on"   test "$(bob_switch)" = 403
check "it stays off"                       decides agents
}
