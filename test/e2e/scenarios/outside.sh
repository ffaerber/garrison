# shellcheck shell=bash
# outside: who works on a repo from outside Garrison cannot break or open
# anything by it (docs/git.md, "main" and "A program of yours"). alice gives
# a program of hers a token that only proposes: it tries every other way in,
# then proposes a page's note, which an agent reads and she merges. Then she
# pushes herself: a harmless change merges itself once it was read and
# built; one with a password in it does not, and she decides. From the
# fixture deploy, where todo's human in the loop is on and she is alone.
section_outside() {
[ -s $ETC/llm-api-key ] || { echo "skip  no LLM key in $ETC/llm-api-key"; return 0; }
local web_repo=$api/repos/todo/web git_url=https://git.garrison.$DOMAIN secret="" said="" n="" m start
# token_for DIR NAME JSON: alice makes the token JSON in the app, for git in
# DIR as NAME.
token_for() {
  [ "$(api_send alice POST /v1/tokens "$3")" = 201 ] || { echo "no token: $(head -c 300 "$tmp/api-alice.json")"; return 1; }
  secret=$(api_answer alice secret)
  (umask 077; mkdir -p "$1"; printf 'machine git.garrison.%s login alice password %s\n' "$DOMAIN" "$secret" > "$1/.netrc")
}
# in_dir DIR ARGS: git in DIR, as the token there.
in_dir() {
  local dir=$1; shift
  HOME=$dir GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 git -c http.sslCAInfo="$ETC/trust.crt" \
    -c "http.curloptResolve=git.garrison.$DOMAIN:443:127.0.0.1" -c user.name=x -c user.email=x@home.test -C "$dir" "$@" 2>&1
}
# proposes DIR MESSAGE: commits what is changed in DIR/web and pushes it to
# refs/for/main; what git says is in $said, the change's number in $n. So it
# is called plainly, as check's commands keep no variables; proposed is the
# check after it.
proposes() {
  in_dir "$1" -C web add -A >/dev/null; in_dir "$1" -C web commit -qm "$2" >/dev/null
  said=$(in_dir "$1" -C web push origin HEAD:refs/for/main)
  n=$(sed -n 's/.*change #\([0-9]*\):.*/\1/p' <<<"$said" | head -n1)
}
proposed() { [ -n "$n" ] || { echo "$said"; return 1; }; }
head_now() { git_api "" "$web_repo/changes/${1:-0}" | jval 'd["head_sha"]'; }
review_of() { check_of "$web_repo" "$1" garrison/review; }
reviewed() { review_of "$1" | grep -q "^$2"; }
built() { [ "$(check_of "$web_repo" "$1" build | cut -d' ' -f1)" = success ]; }

echo "# a program of alice's"
token_for "$tmp/program" claude '{"name":"claude","days":7,"repos":["todo/web"]}' || true
check "alice makes a token for a program, for todo/web and a week" test -n "$secret"
check "it clones todo/web"                 in_dir "$tmp/program" clone -q "$git_url/todo/web.git" web
no_clone() { ! in_dir "$tmp/program" clone -q "$git_url/$1.git" "x-$RANDOM" >/dev/null; }
check "but not todo/quotes, which alice may" no_clone todo/quotes
check "nor the unit's config"              no_clone todo/config
in_dir "$tmp/program" -C web checkout -q -b work >/dev/null
printf '\nWritten by a program.\n' >> "$tmp/program/web/README.md"
in_dir "$tmp/program" -C web commit -qam "A note in the README" >/dev/null
no_push() { said=$(in_dir "$tmp/program" -C web push origin "HEAD:$1") && return 1; grep -q "only proposes\|protected" <<<"$said"; }
for m in main dev work refs/tags/v9; do
  check "it cannot push $m"                no_push "$m"
done
program_api() { web -o /dev/null -w '%{http_code}' -u "alice:$secret" -X "$1" -H 'Content-Type: application/json' ${3:+-d "$3"} "$api/$2"; }
check "it cannot make itself another token" test "$(program_api POST accounts/alice/tokens '{"name":"more"}')" = 403
check "it cannot say that a build passed"  test "$(program_api POST "repos/todo/web/checks/$(branch_sha "$web_repo" main)" '{"context":"build","state":"success"}')" = 403
proposes "$tmp/program" "A note in the README" || true
check "it proposes its change" proposed
check "and is told that a person merges it" grep -q "someone who may merge" <<<"$said"
m=$n
via() { [ "$(api_send alice GET "/v1/changes/todo/web/$m")" = 200 ] && [ "$(api_answer alice via)" = claude ]; }
check "the app says whose program it was"  via
check "an agent reads it, and finds nothing serious" until_true 900 reviewed "$m" success
check "its build passes"                   until_true 900 built "$m"
check "the program reads how it went"      test "$(program_api GET "repos/todo/web/changes/$m")" = 200
check "it is not merged by itself"         change_is "$web_repo" "$m" open
check "nor can the program merge it"       test "$(program_api POST "repos/todo/web/changes/$m/merge" '{}')" = 403
check "alice merges it"                    test "$(merge_at alice "$web_repo" "$m")" = 200

echo "# alice pushes from her computer"
token_for "$tmp/laptop" laptop '{"name":"laptop"}' || true
check "she clones with a token of her own" in_dir "$tmp/laptop" clone -q "$git_url/todo/web.git" web
start=$(feed_mark alice ns=todo)
printf '\nAnd a line by alice.\n' >> "$tmp/laptop/web/README.md"
proposes "$tmp/laptop" "A line in the README" || true
check "she proposes a line in the README" proposed
check "it merges itself once it was read and built" until_true 1200 change_is "$web_repo" "$n" merged
check "the review is in its check"         reviewed "$n" success
in_dir "$tmp/laptop" -C web fetch -q origin >/dev/null; in_dir "$tmp/laptop" -C web reset -q --hard origin/main >/dev/null
printf 'SMTP_HOST=smtp.freshdry.example\nSMTP_USER=todo@freshdry.example\nSMTP_PASSWORD=%s\n' "Zk4-$RANDOM-9Tq" > "$tmp/laptop/web/mail.env"
proposes "$tmp/laptop" "Settings for the mails" || true
check "she proposes one with a password in a file" proposed
check "the agent holds it back"            until_true 900 reviewed "$n" failure
printf 'note  it says: %s\n' "$(review_of "$n" | head -c 300)"
check "without repeating the password"     bash -c '! grep -q "$1" <<<"$0"' "$(git_api "" "$web_repo/changes/$n")" "$(sed -n 's/^SMTP_PASSWORD=//p' "$tmp/laptop/web/mail.env")"
check "the unit's feed tells it"           await_event alice ns=todo 60 "'reviewer' in (e.get('agent') or '') and 'serious' in (e.get('detail') or '') + (e.get('title') or '')" "$start"
check "its build passes"                   until_true 900 built "$n"
sleep 20
check "and still it is not merged"         change_is "$web_repo" "$n" open
held() { [ "$(api_send alice GET "/v1/changes/todo/web/$n")" = 200 ] && grep -q "holds it back" <<<"$(api_answer alice waits)"; }
check "her page says that she decides"     held
# She proposes it anew, without the file in any commit: a change of its own.
rm "$tmp/laptop/web/mail.env"; printf '\nThe mails are set up on the Secrets page.\n' >> "$tmp/laptop/web/README.md"
m=$n
in_dir "$tmp/laptop" -C web add -A >/dev/null; in_dir "$tmp/laptop" -C web commit -q --amend -m "Where the mails are set up" >/dev/null
proposes "$tmp/laptop" "Where the mails are set up" || true
check "she proposes it anew without the password" proposed
close_change "$web_repo" "$m"
check "which merges itself"                until_true 1200 change_is "$web_repo" "$n" merged
}
