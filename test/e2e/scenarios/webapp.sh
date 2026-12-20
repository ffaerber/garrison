# shellcheck shell=bash
# webapp: the pattern web-app (skills/web-app in garrison/config) on a real
# install. The unit bakery gets an API and a front end, repos of their own
# from the templates go-api and svelte-web, and the stack the API's README
# shows: one hostname, the front end at /, the API at /api in two copies,
# its migrations as the job before each deploy and its end-to-end tests as
# the job after it. Checked: both build, the page and the API answer
# through the sign-in and only through it, the migrations and the
# end-to-end tests ran, live events reach a browser's stream whichever copy
# serves it, and a push to the front end's repo alone deploys it again
# ({{commit:<repo>}}). No LLM. From the fixture login.
section_webapp() {
echo "# the unit bakery, with shop-api and shop-web from the templates go-api and svelte-web"
local hp=$api/repos/bakery st=shop.bakery ns host mark web_sha api_sha
ns=$(app_ns $st)
host=shop.bakery.$DOMAIN
check "alice makes the unit bakery"        test "$(make_unit bakery "bakery: the shop")" = 200
has_config() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$hp/config/raw/members.yaml?ref=main")" = 200 ]; }
check "it has its config"                  until_true 120 has_config
render_app go-api bakery shop-api "$tmp/shop-api"
render_app svelte-web bakery shop-web "$tmp/shop-web"
sed 's/<app>/shop/g' "$tmp/shop-api.stack.yaml" > "$tmp/shop.yaml"
check "the stack is the API's README's"    grep -q '{{commit:shop-web}}' "$tmp/shop.yaml"
check "alice pushes bakery/shop-api"       installer/push-repo.sh --update bakery/shop-api "$tmp/shop-api"
check "and bakery/shop-web"                installer/push-repo.sh --update bakery/shop-web "$tmp/shop-web"
# built REPO: the newest commit of main of bakery/REPO has passed its build.
built() {
  local sha; sha=$(branch_sha "$hp/$1" main) && [ -n "$sha" ] &&
    builds_of "$hp/$1" "$sha" | python3 -c 'import json,sys; b=json.load(sys.stdin); sys.exit(0 if b and all(x["state"] == "success" for x in b) else 1)'
}
check "the API is built, its tests passed" until_true 1500 built shop-api
check "the front end too"                  until_true 1500 built shop-web
api_sha=$(branch_sha "$hp/shop-api" main)
web_sha=$(branch_sha "$hp/shop-web" main)

echo "# one stack for both: the front end at /, the API at /api, its jobs around each deploy"
mark=$(feed_mark alice ns=bakery)
check "alice adds the stack shop"          set_stack bakery shop "$tmp/shop.yaml"
deployed() { garrison applied | grep -q "^app bakery/shop@main $st ${api_sha:0:12}"; }
check "it is deployed at the API's commit" until_true 900 deployed
ready() { [ "$(kubectl --namespace "$ns" get deployment api -o jsonpath='{.status.readyReplicas}')" = 2 ] &&
  [ "$(kubectl --namespace "$ns" get deployment web -o jsonpath='{.status.readyReplicas}')" = 1 ]; }
check "two copies of the API run, ready"   until_true 300 ready
web_image() { kubectl --namespace "$ns" get deployment web -o jsonpath='{.spec.template.spec.containers[0].image}'; }
check "the front end at its own commit"    grep -q ":${web_sha:0:12}$" <<<"$(web_image)"
# ran NAME WHEN: the feed's condition for the job NAME of shop's main that
# ran WHEN (before, after) the rollout.
ran() { echo "e['kind'] == 'job' and e['status'] == 'ok' and 'job $1 of $st ran $2 the rollout' in e['title']"; }
check "the migrations ran before it"       await_event alice ns=bakery 600 "$(ran schema before)" "$mark"
check "the end-to-end tests after it"      await_event alice ns=bakery 600 "$(ran e2e after)" "$mark"
db() { in_app $st db psql -U app -d app -Atc "$1"; }
check "the first migration is applied"     test "$(db "SELECT name FROM schema_migrations")" = 0001_start.sql

echo "# through the sign-in: the page, and the API below /api"
signed_in() { sso_login "$tmp/shop.jar" "https://$host/" "$TEST_PASSWORD" "$tmp/shop.html" alice >/dev/null 2>&1 && grep -q '<title>shop-web</title>' "$tmp/shop.html"; }
check "alice signs in and gets the page"   until_true 120 signed_in
check "the API says who she is"            test "$(web -b "$tmp/shop.jar" "https://$host/api/me")" = '{"name":"alice"}'
check "its health"                         grep -q '"status":"ok"' <<<"$(web -b "$tmp/shop.jar" "https://$host/api/health")"
check "nobody signed in is sent to sign in" test "$(web -o /dev/null -w '%{http_code}' "https://$host/api/me")" = 302
# From inside, past Traefik, without the ingress key: refused, whoever it names.
direct() { in_app $st web wget -q -O- --header 'X-Auth-Request-Preferred-Username: alice' http://api:8080/api/me 2>&1; }
check "a direct call naming alice is refused" grep -q '403' <<<"$(direct)"

echo "# live: an event reaches the stream of a browser, whichever copy serves it"
# Twice, so both copies are likely to serve one: each passes on every event.
local i
for i in 1 2; do
  : > "$tmp/shop-events-$i"
  web -N -b "$tmp/shop.jar" --max-time 8 "https://$host/api/events" > "$tmp/shop-events-$i" 2>/dev/null &
  sleep 2
  db "SELECT pg_notify('app_events', '{\"name\":\"item-changed\",\"data\":{\"id\":$i}}')" >/dev/null
  wait
  check "stream $i: hello, then the event"    grep -q "data: {\"id\":$i}" "$tmp/shop-events-$i"
  check "stream $i began with hello"          grep -q '^event: hello' "$tmp/shop-events-$i"
done

echo "# a push to the front end's repo alone deploys the environment again"
sed -i 's|<p data-testid="live">|<p data-testid="hello">Fresh bread.</p>\n  <p data-testid="live">|' "$tmp/shop-web/src/App.svelte"
mark=$(feed_mark alice ns=bakery)
check "alice changes the page"             installer/push-repo.sh --update bakery/shop-web "$tmp/shop-web"
new_web=$(branch_sha "$hp/shop-web" main)
check "it is a new commit"                 test "$new_web" != "$web_sha"
check "it is built"                        until_true 1500 built shop-web
at_new() { grep -q ":${new_web:0:12}$" <<<"$(web_image)" && kubectl --namespace "$ns" rollout status deployment/web --timeout 10s >/dev/null 2>&1; }
check "the front end runs it"              until_true 600 at_new
check "the API stays at its commit"        deployed
check "the end-to-end tests ran again"     await_event alice ns=bakery 600 "$(ran e2e after)" "$mark"
fresh() { web -b "$tmp/shop.jar" "https://$host/" | grep -o 'src="/assets/[^"]*\.js"' | sed 's/src="//; s/"//' | while read -r js; do web -b "$tmp/shop.jar" "https://$host$js"; done | grep -q 'Fresh bread'; }
check "the page has the change"            until_true 120 fresh
}
