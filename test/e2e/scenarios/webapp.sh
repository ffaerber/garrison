# shellcheck shell=bash
# webapp: the pattern web-app (skills/web-app in garrison/config) on a real
# install. The unit bakery gets an API and a front end, repos of their own
# from the templates go-api and svelte-web, and the stack the API's README
# shows: an address for each part, the API in two copies,
# its migrations as the job before each deploy and its end-to-end tests as
# the job after it. Checked: both build, the page and the API answer
# through the sign-in and only through it, the migrations and the
# end-to-end tests ran, live events reach a browser's stream whichever copy
# serves it, and a push to the front end's repo alone deploys it again
# ({{commit:<repo>}}). No LLM. From the fixture login.
section_webapp() {
echo "# the unit bakery, with api and web from the templates go-api and svelte-web"
local hp=$api/repos/bakery st=web.bakery ns host at mark web_sha api_sha
ns=$(app_ns $st)
host=bakery.$DOMAIN
at=api.bakery.$DOMAIN
check "alice makes the unit bakery"        test "$(make_unit bakery "bakery: the shop")" = 200
has_config() { [ "$(git_api "" -o /dev/null -w '%{http_code}' "$hp/config/raw/members.yaml?ref=main")" = 200 ]; }
check "it has its config"                  until_true 120 has_config
render_app go-api bakery api "$tmp/api"
render_app svelte-web bakery web "$tmp/web"
cp "$tmp/api.stack.yaml" "$tmp/shop.yaml"
check "the stack is the API's README's"    grep -q '{{commit:web}}' "$tmp/shop.yaml"
check "alice pushes bakery/api"       installer/push-repo.sh --update bakery/api "$tmp/api"
check "and bakery/web"                installer/push-repo.sh --update bakery/web "$tmp/web"
# built REPO: the newest commit of main of bakery/REPO has passed its build.
built() {
  local sha; sha=$(branch_sha "$hp/$1" main) && [ -n "$sha" ] &&
    builds_of "$hp/$1" "$sha" | python3 -c 'import json,sys; b=json.load(sys.stdin); sys.exit(0 if b and all(x["state"] == "success" for x in b) else 1)'
}
check "the API is built, its tests passed" until_true 1500 built api
check "the front end too"                  until_true 1500 built web
api_sha=$(branch_sha "$hp/api" main)
web_sha=$(branch_sha "$hp/web" main)

echo "# one stack for both, the API's jobs around each deploy"
mark=$(feed_mark alice ns=bakery)
check "alice adds the stack web"           set_stack bakery web "$tmp/shop.yaml"
deployed() { garrison applied | grep -q "^app bakery/web@main $st ${api_sha:0:12}"; }
check "it is deployed at the API's commit" until_true 900 deployed
ready() { [ "$(kubectl --namespace "$ns" get deployment api -o jsonpath='{.status.readyReplicas}')" = 2 ] &&
  [ "$(kubectl --namespace "$ns" get deployment web -o jsonpath='{.status.readyReplicas}')" = 1 ]; }
check "two copies of the API run, ready"   until_true 300 ready
web_image() { kubectl --namespace "$ns" get deployment web -o jsonpath='{.spec.template.spec.containers[0].image}'; }
check "the front end at its own commit"    grep -q ":${web_sha:0:12}$" <<<"$(web_image)"
# ran NAME WHEN: the feed's condition for the job NAME of web's main that
# ran WHEN (before, after) the rollout.
ran() { echo "e['kind'] == 'job' and e['status'] == 'ok' and 'job $1 of $st ran $2 the rollout' in e['title']"; }
check "the migrations ran before it"       await_event alice ns=bakery 600 "$(ran schema before)" "$mark"
check "the end-to-end tests after it"      await_event alice ns=bakery 600 "$(ran e2e after)" "$mark"
db() { in_app $st db psql -U app -d app -Atc "$1"; }
check "the first migration is applied"     test "$(db "SELECT name FROM schema_migrations")" = 0001_start.sql

echo "# through the sign-in: the page, and the API at its own address"
signed_in() { sso_login "$tmp/shop.jar" "https://$host/" "$TEST_PASSWORD" "$tmp/shop.html" alice >/dev/null 2>&1 && grep -q '<title>web</title>' "$tmp/shop.html"; }
check "alice signs in and gets the page"   until_true 120 signed_in
check "the API says who she is"            test "$(web -b "$tmp/shop.jar" "https://$at/me")" = '{"name":"alice"}'
check "its health"                         grep -q '"status":"ok"' <<<"$(web -b "$tmp/shop.jar" "https://$at/health")"
check "nobody signed in is sent to sign in" test "$(web -o /dev/null -w '%{http_code}' "https://$at/me")" = 302
# From inside, past Traefik, without the ingress key: refused, whoever it names.
direct() { in_app $st web wget -q -O- --header 'X-Auth-Request-Preferred-Username: alice' http://api:8080/me 2>&1; }
check "a direct call naming alice is refused" grep -q '403' <<<"$(direct)"

echo "# the page may call the API from the browser, and no other page may"
# preflight ORIGIN: what a browser is told that asks, without a sign-in,
# whether a page at ORIGIN may send the API a change.
preflight() { web -o /dev/null -D - -X OPTIONS -H "Origin: $1" -H 'Access-Control-Request-Method: POST' -H 'Access-Control-Request-Headers: content-type' "https://$at/me" | tr -d '\r'; }
# answer ORIGIN: the headers alice's browser gets for a call from there.
answer() { web -o /dev/null -D - -b "$tmp/shop.jar" -H "Origin: $1" "https://$at/me" | tr -d '\r'; }
allowed() { grep -qix "access-control-allow-origin: $1" <<<"$2" && grep -qix 'access-control-allow-credentials: true' <<<"$2"; }
refused() { grep -q '^HTTP/' <<<"$1" && ! grep -qi '^access-control-allow-origin:' <<<"$1"; }
check "the page is told where the API is"  grep -qF "window.API_URL = \"https://$at/\"" <<<"$(web -b "$tmp/shop.jar" "https://$host/config.js")"
check "web.bakery is the same page"        grep -q '<title>web</title>' <<<"$(web -b "$tmp/shop.jar" "https://web.$host/")"
check "bakery's page may ask"              allowed "https://$host" "$(preflight "https://$host")"
check "so may web.bakery's"                allowed "https://web.$host" "$(preflight "https://web.$host")"
check "another unit's page may not"        refused "$(preflight "https://todo.$DOMAIN")"
check "its own page can read the answer"   allowed "https://$host" "$(answer "https://$host")"
check "another cannot"                     refused "$(answer "https://todo.$DOMAIN")"
from() { web -o /dev/null -w '%{http_code}' -b "$tmp/shop.jar" -X POST -H "Origin: $1" "https://$at/me"; }
check "a change from another page: 403"    test "$(from "https://todo.$DOMAIN")" = 403
check "from its own it reaches the API"    test "$(from "https://$host")" = 405

echo "# live: an event reaches the stream of a browser, whichever copy serves it"
# Twice, so both copies are likely to serve one: each passes on every event.
local i
for i in 1 2; do
  : > "$tmp/shop-events-$i"
  web -N -b "$tmp/shop.jar" --max-time 8 "https://$at/events" > "$tmp/shop-events-$i" 2>/dev/null &
  sleep 2
  db "SELECT pg_notify('app_events', '{\"name\":\"item-changed\",\"data\":{\"id\":$i}}')" >/dev/null
  wait
  check "stream $i: hello, then the event"    grep -q "data: {\"id\":$i}" "$tmp/shop-events-$i"
  check "stream $i began with hello"          grep -q '^event: hello' "$tmp/shop-events-$i"
done

echo "# a push to the front end's repo alone deploys the environment again"
sed -i 's|<p data-testid="live">|<p data-testid="hello">Fresh bread.</p>\n  <p data-testid="live">|' "$tmp/web/src/App.svelte"
mark=$(feed_mark alice ns=bakery)
check "alice changes the page"             installer/push-repo.sh --update bakery/web "$tmp/web"
new_web=$(branch_sha "$hp/web" main)
check "it is a new commit"                 test "$new_web" != "$web_sha"
check "it is built"                        until_true 1500 built web
at_new() { grep -q ":${new_web:0:12}$" <<<"$(web_image)" && kubectl --namespace "$ns" rollout status deployment/web --timeout 10s >/dev/null 2>&1; }
check "the front end runs it"              until_true 600 at_new
check "the API stays at its commit"        deployed
check "the end-to-end tests ran again"     await_event alice ns=bakery 600 "$(ran e2e after)" "$mark"
fresh() { web -b "$tmp/shop.jar" "https://$host/" | grep -o 'src="/assets/[^"]*\.js"' | sed 's/src="//; s/"//' | while read -r js; do web -b "$tmp/shop.jar" "https://$host$js"; done | grep -q 'Fresh bread'; }
check "the page has the change"            until_true 120 fresh
}
