# shellcheck shell=bash
# share: alice sends an app of todo to friends by a link (docs/sharing.md).
# Without an account they are guests of that app: each browser one of its
# own, at the app's page and its back end, and nowhere else. Taken back,
# the link and its guests are turned away. No agents. Here with curl, then
# the same clicked in the browser (test/ui/share.py). The app is whoami,
# which answers with the headers it got.
section_share() {
local game="https://game.todo.$DOMAIN" echo="https://echo.todo.$DOMAIN" jar=$tmp/guest.jar jar2=$tmp/guest2.jar link id
echo "# a private app with a back end of its own address"
printf 'entrypoint: web\nservices:\n  web: { image: "traefik/whoami:v1.12.0", port: 80 }\n  echo: { image: "traefik/whoami:v1.12.0", port: 80, public: echo }\nenvironments:\n  main: { private: true }\n' > "$tmp/game.yaml"
check "alice adds game to todo"            set_config todo stacks/game.yaml "$tmp/game.yaml"
# status URL [CURL...]: the status of a request without following it.
status() { web -o "$tmp/share.html" -w '%{http_code}' "$@"; }
closed() { [ "$(status "$game/")" = 302 ]; }
check "it asks for a sign-in"              until_true 300 closed
runs() { api_as alice /v1/apps | python3 -c 'import json,sys; sys.exit(0 if any(a["unit"]=="todo" and a["app"]=="game" and a["state"]=="up" and a["access"]=="people" and a.get("share") for a in json.load(sys.stdin)) else 1)'; }
check "alice may share it"                 until_true 120 runs
as_alice() { sso_login "$tmp/share-alice.jar" "$game/" "$TEST_PASSWORD" "$tmp/share-alice.html" alice >/dev/null && grep -qi '^X-Auth-Request-Preferred-Username: alice' "$tmp/share-alice.html"; }
check "signed in, the app knows her"       until_true 60 as_alice

echo "# a link, and two friends without an account"
check "alice makes a link for a day"       test "$(api_send alice POST /v1/apps/todo/game.todo/links '{"days":1}')" = 200
link=$(api_answer alice link)
check "to the app's own address"           bash -c "[[ '$link' == $game/.garrison/link/* ]]"
join_as() { web -L -c "$1" -b "$1" -o "$2" "$link" && grep -qiE '^X-Auth-Request-Preferred-Username: guest-[0-9a-f]+' "$2"; }
who_in() { grep -i '^X-Auth-Request-Preferred-Username:' "$1" | tr -d '\r' | awk '{print $2}'; }
check "a friend opens it and is in, as a guest" join_as "$jar" "$tmp/guest1"
check "with a name to go by"               grep -qiE '^X-Garrison-Guest: [A-Z][a-z]+ [A-Z][a-z]+' "$tmp/guest1"
check "and the ingress key, so the app may believe it" grep -qi '^X-Garrison-Ingress: [0-9a-f]' "$tmp/guest1"
check "another friend is another guest"    join_as "$jar2" "$tmp/guest2"
check "not the first one"                  test "$(who_in "$tmp/guest1")" != "$(who_in "$tmp/guest2")"
same_there() { [ "$(status -b "$jar" "$echo/")" = 200 ] && [ "$(who_in "$tmp/share.html")" = "$(who_in "$tmp/guest1")" ]; }
check "the back end knows the first by the same id" same_there
web -b "$jar" -H 'X-Auth-Request-Preferred-Username: alice' -H 'X-Garrison-Guest: alice' -o "$tmp/forged" "$game/"
check "a guest who says they are alice stays a guest" bash -c "! grep -qi ': alice' '$tmp/forged' && grep -qi 'Username: guest-' '$tmp/forged'"

echo "# the link opens nothing else"
check "not todo's own app"                 test "$(status -b "$jar" "https://web.todo.$DOMAIN/")" = 302
check "not Garrison's app"                 test "$(status -b "$jar" "https://app.garrison.$DOMAIN/")" = 302
check "not its API"                        test "$(status -b "$jar" "https://api.garrison.$DOMAIN/v1/me")" != 200
check "a made-up link opens nothing"       test "$(status "$game/.garrison/link/AAAAAAAAAAAAAAAAAAAAAA")" = 410

echo "# taken back"
id=$(api_as alice /v1/apps | jval 'next(l["id"] for a in d if a["app"]=="game" for l in a["links"])')
check "alice takes the link back"          test "$(api_send alice DELETE "/v1/apps/links/$id")" = 200
over() { [ "$(status -H 'Accept: text/html' -b "$jar" "$game/")" = 410 ] && grep -q 'does not work any more' "$tmp/share.html"; }
check "the guest is told so, in plain words" until_true 30 over
check "the link too"                       test "$(status "$link")" = 410
check "alice still gets in"                as_alice

ui_run share

echo "# gone with the app"
check "alice makes one more link"          test "$(api_send alice POST /v1/apps/todo/game.todo/links '{}')" = 200
link=$(api_answer alice link)
check "alice takes game down"              set_config todo stacks/game.yaml -
ended() { kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "select count(*) from app_links where app = 'game' and expires > now()" | grep -q '^0'; }
check "its links end with it"              until_true 120 ended
}
