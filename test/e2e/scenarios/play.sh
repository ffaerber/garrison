# shellcheck shell=bash
# play: an agent tries a game with two players at once (docs/play.md). The
# game (test/e2e/apps/taps) is private, and shows everyone everybody's
# points. In the browser (test/ui/play.py) alice asks the sentry to play it
# and watches the film in the chat. Then the game's own log says that two
# guests were there, each a player of their own, and that neither was the
# agent's account or alice.
section_play() {
echo "# a game of todo, behind the sign-in"
check "its source goes to todo/taps"       installer/push-repo.sh --update todo/taps test/e2e/apps/taps
check "alice adds its stack"               set_config todo stacks/taps.yaml test/e2e/apps/stacks/taps.yaml
taps_up() { garrison applied | grep -q "^app todo/taps@main taps.todo " && [ "$(web -o /dev/null -w '%{http_code}' "https://taps.todo.$DOMAIN/")" = 302 ]; }
check "it is built, runs, and asks for a sign-in" until_true 900 taps_up

ui_run play

echo "# who played"
taps_log() { kubectl --namespace app-todo-taps logs deployment/web --tail=-1; }
taps_log > "$tmp/taps.log"
check "the sentry used play, for alice"    grep -qE "mcp: alice: [a-z0-9-]+/sentry: play" <<<"$(logs_since 1h gateway)"
check "two guests tapped"                  test "$(grep -oE 'tap by guest-[0-9a-f]+' "$tmp/taps.log" | sort -u | wc -l)" -ge 2
check "and nobody else did"                bash -c "! grep 'tap by' '$tmp/taps.log' | grep -qv 'tap by guest-'"
film=$(cat /var/tmp/garrison-ui/film.txt 2>/dev/null)
film_code() { feed "$1" /api/events?limit=1 >/dev/null; web -b "$tmp/home-$1.jar" -o "$tmp/film.webm" -w '%{http_code}' "$film"; }
check "the film is a WebM, for alice"      bash -c '[ "$0" = 200 ] && [ "$(head -c 4 "$1" | od -An -tx1 | tr -d " \n")" = 1a45dfa3 ]' "$(film_code alice)" "$tmp/film.webm"
check "without a sign-in it is not shown"  test "$(web -o /dev/null -w '%{http_code}' "$film")" != 200
}
