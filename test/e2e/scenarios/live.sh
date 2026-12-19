# shellcheck shell=bash
# live: two people on one list, live. alice has todo's agents add shared
# lists and live updates to its app (test/apps/todo-shared.md); then it lets
# alice share a list with bob, and every change shows on the other's page
# at once: the page sends it to the app, the app stores it in Postgres,
# whose NOTIFY every replica of the app LISTENs for, and the app pushes it
# to every open page of the list as a server-sent event. Here, through
# Traefik and the sign-in (the stream must pass both unbuffered); in the
# browser (test/ui/live.py), alice and bob side by side, carol joining by
# link, bob removed, the app restarted under them, and how long a change
# takes from one person's click to the other's screen.

# as WHO ARGS...: a request of WHO to todo's app, signed in (live_login).
as() { local who=$1; shift; web -b "$tmp/live-$who.jar" -H "Origin: https://todo.todo.$DOMAIN" -H 'Content-Type: application/json' "$@"; }
live_login() {
  sso_login "$tmp/live-$1.jar" "https://todo.todo.$DOMAIN/" "$TEST_PASSWORD" "$tmp/live-$1.html" "$1" >/dev/null 2>&1
  [ "$(as "$1" -o /dev/null -w '%{http_code}' "https://todo.todo.$DOMAIN/api/lists")" = 200 ]
}
# listen_live WHO: WHO's stream of events, in the background, to $tmp/events-WHO.
listen_live() {
  web -N --max-time 600 -b "$tmp/live-$1.jar" "https://todo.todo.$DOMAIN/events" > "$tmp/events-$1" 2>/dev/null &
}
# heard WHO TEXT: WHO's stream has carried TEXT.
heard() { grep -qF "$2" "$tmp/events-$1"; }

# shared_ready: what is missing of the shared lists alice asked for, one
# line each; succeeds once they are there.
shared_ready() {
  local miss=0
  garrison applied | grep -q "^app todo/todo@main " || { echo "main is not deployed as todo"; return 1; }
  live_login alice || { echo "GET /api/lists does not answer 200"; return 1; }
  web -b "$tmp/live-alice.jar" "https://todo.todo.$DOMAIN/" > "$tmp/ready-page.html"
  python3 - "$tmp/ready-page.html" <<'PY' || { echo 'the page has no <form method="post" action="/lists"> with <input name="name"> in <nav>'; miss=1; }
import re, sys
page = open(sys.argv[1]).read()
nav = re.search(r"<nav\b.*?</nav>", page, re.S | re.I)
form = nav and re.search(r"<form\b[^>]*action=\"/lists\"[^>]*>.*?</form>", nav.group(0), re.S | re.I)
sys.exit(0 if form and re.search(r"<input\b[^>]*name=\"name\"", form.group(0), re.I) else 1)
PY
  # The stream stays open: curl ends at its --max-time, failing, and under
  # pipefail a pipe into grep would fail with it. What it read is kept.
  local stream; stream=$(web -N --max-time 3 -b "$tmp/live-alice.jar" "https://todo.todo.$DOMAIN/events" 2>/dev/null)
  # A browser's EventSource drops an event with empty data: hello needs some.
  grep -A1 '^event: hello' <<<"$stream" | grep -q '^data: *[^ ]' ||
    { echo "GET /events sends no event: hello with data (data: {}); one with empty data never reaches the page"; miss=1; }
  [ $miss = 0 ] || return 1
  # What the scenario then checks: bob, on his stream, hears at once that
  # alice shared a list with him, a todo she adds to it, and that she
  # removed him. Once per
  # deployed commit, as each try makes a list: its answer is kept for the
  # next calls until the agents deploy again.
  local deployed; deployed=$(garrison applied | grep "^app todo/todo@main ")
  if [ "$deployed" = "$(head -n 1 "$tmp/ready-probe" 2>/dev/null)" ]; then
    tail -n +2 "$tmp/ready-probe"
    [ "$(wc -l < "$tmp/ready-probe")" -le 1 ]; return
  fi
  live_login bob || { echo "bob cannot sign in to the app"; return 1; }
  web -N --max-time 8 -b "$tmp/live-bob.jar" "https://todo.todo.$DOMAIN/events" > "$tmp/ready-bob" 2>/dev/null &
  local listener=$! list change=ready-$RANDOM
  sleep 1
  list=$(as alice -X POST -d '{"name":"Ready check"}' "https://todo.todo.$DOMAIN/api/lists" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' 2>/dev/null)
  as alice -o /dev/null -X POST -d '{"name":"bob"}' "https://todo.todo.$DOMAIN/api/lists/$list/members"
  sleep 2
  as alice -o /dev/null -X POST -H "X-Change: $change" -d "{\"title\":\"Ready\",\"list\":${list:-0}}" "https://todo.todo.$DOMAIN/api/todos"
  sleep 1
  as alice -o /dev/null -X DELETE "https://todo.todo.$DOMAIN/api/lists/${list:-0}/members/bob"
  wait "$listener"
  {
    echo "$deployed"
    grep -qF '"lists":true' "$tmp/ready-bob" ||
      echo "POST /api/lists/ID/members {\"name\":\"bob\"}: bob's open GET /events gets no event: change with {\"lists\": true}"
    grep -qF "\"id\":\"$change\"" "$tmp/ready-bob" ||
      echo "POST /api/todos with X-Change: $change, to a list shared with bob: his open GET /events gets no event: change with \"id\":\"$change\""
    [ "$(grep -cF '"lists":true' "$tmp/ready-bob")" -ge 2 ] ||
      echo "DELETE /api/lists/ID/members/bob: bob's open GET /events gets no event: change with {\"lists\": true}, so his page still shows the list"
  } > "$tmp/ready-probe"
  tail -n +2 "$tmp/ready-probe"
  [ "$(wc -l < "$tmp/ready-probe")" -le 1 ]
}

section_live() {
  local app=https://todo.todo.$DOMAIN list
  echo "# alice has the agents add shared lists, live"
  check "alice signs in to the app"         until_true 120 home_login alice
  # Its agents merge and deploy it by themselves meanwhile, as in a new unit.
  # agents_decide: alice switches the human in the loop off. That is a
  # change of todo/config another person approves (here a root admin);
  # alice merges it, and autonomy.yaml then says the agents decide.
  agents_decide() {
    local n i
    [ "$(api_send alice POST /v1/units/todo/decide '{"decide":"agents"}')" = 200 ] || return 1
    n=$(api_answer alice change)
    if [ "$(api_answer alice done)" != True ]; then
      [ -n "$n" ] && [ "$(approve "" "$api/repos/todo/config" "$n")" = 201 ] || { echo "cannot approve config#$n"; return 1; }
      for i in $(seq 30); do [ "$(merge_at alice "$api/repos/todo/config" "$n")" = 200 ] && break; sleep 2; done
    fi
    decided() { git_api "" -f "$api/repos/todo/config/raw/autonomy.yaml" | grep -q '^decide: agents'; }
    until_true 60 decided || { echo "autonomy.yaml does not say agents (config#$n)"; return 1; }
  }
  check "alice turns the human in the loop off in todo" agents_decide
  check "she asks for it; the agents add it" app_by_agents todo alice test/apps/todo-shared.md shared_ready
  for who in alice bob carol; do check "$who signs in to todo's app" until_true 120 live_login "$who"; done
  echo "# the stream, through Traefik and the sign-in"
  listen_live bob
  check "bob's stream opens"                until_true 20 heard bob "event: hello"
  list=$(as alice -X POST -d '{"name":"Hardware store"}' "$app/api/lists" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
  check "alice makes a list"                test -n "$list"
  check "bob may not read it yet"           test "$(as bob -o /dev/null -w '%{http_code}' "$app/api/todos?list=$list")" = 404
  check "alice shares it with bob, by name" test "$(as alice -o /dev/null -w '%{http_code}' -X POST -d '{"name":"bob"}' "$app/api/lists/$list/members")" = 204
  check "bob's stream tells him, at once"   until_true 3 heard bob '"lists":true'
  as alice -X POST -H 'X-Change: live-1' -d "{\"title\":\"Nails\",\"list\":$list}" "$app/api/todos" >/dev/null
  check "alice adds Nails: bob hears it within 3 s" until_true 3 heard bob '"id":"live-1"'
  check "and reads it"                      grep -q '"title":"Nails","done":false,"created_by":"alice"' <<<"$(as bob "$app/api/todos?list=$list")"
  check "carol, not on the list, may not"   test "$(as carol -o /dev/null -w '%{http_code}' "$app/api/todos?list=$list")" = 404
  check "the app logs the change's way" bash -c 'kubectl --namespace app-todo-todo logs --selector garrison.io/service=web --tail=200 | grep -q "change live-1: told bob"'
  kill %% 2>/dev/null || true
  # The browser scenario asks for the app's restart with a file in its
  # out/ (it has no kubectl): the app's pod is deleted, and its
  # Deployment starts another.
  local out=/var/tmp/garrison-ui
  ( for _ in $(seq 1800); do
      if [ -f "$out/restart-app" ]; then
        rm -f "$out/restart-app"
        kubectl --namespace app-todo-todo logs --selector garrison.io/service=web --tail=-1 > "$tmp/app-before.log" 2>/dev/null
        kubectl --namespace app-todo-todo delete pod --selector garrison.io/service=web --wait=false >/dev/null
        break
      fi
      sleep 1
    done ) &
  ui_run live
  kill %% 2>/dev/null || true
  # Each change's way, with the app's times: stored (the app, after
  # Postgres committed) and told (the app wrote the event to the other's
  # stream), between the click (made) and the other's screen (shown).
  kubectl --namespace app-todo-todo logs --selector garrison.io/service=web --tail=-1 2>/dev/null | cat "$tmp/app-before.log" - > "$tmp/app.log" 2>/dev/null || true
  [ -s "$out/changes.json" ] && python3 - "$out/changes.json" "$tmp/app.log" <<'PY' || true
import datetime, json, re, sys
changes = json.load(open(sys.argv[1]))
log = open(sys.argv[2]).read()
def at(id, what):
    m = re.search(rf"change {re.escape(id)}: {what} at (\S+)", log)
    return datetime.datetime.fromisoformat(m.group(1).replace("Z", "+00:00")).timestamp() * 1000 if m else None
for id, c in changes.items():
    stored, told = at(id, r"\w+ stored"), at(id, "told " + c["to"])
    hops = f"click to stored {stored - c['made']:.0f} ms, stored to told {told - stored:.0f} ms, told to shown {c['shown'] - told:.0f} ms" if stored and told else "the app's times are not in its log (restarted since)"
    print(f"time  {c['what']}: {c['ms']} ms in all; {hops}")
PY
}
