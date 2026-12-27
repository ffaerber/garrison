# shellcheck shell=bash
# invites: links for people, sent by hand (Garrison sends no mail). Here,
# who may make them and what a link refuses; in the browser
# (test/ui/invites.py), carol inviting frank into todo, frank joining, the
# pull request in carol's name that alice approves, bob's password link and
# a revoked one.

# link_of WHO: the link WHO's last request made (api_send).
link_of() { api_answer "$1" link; }
# join_post FIELD=VALUE...: the link's form; prints the status, the page in $tmp/join.html.
join_post() {
  local a=() f
  for f in "$@"; do a+=(--data-urlencode "$f"); done
  web -o "$tmp/join.html" -w '%{http_code}' -H "Origin: https://garrison.$DOMAIN" -X POST "${a[@]}" "https://garrison.$DOMAIN/join"
}

section_invites() {
  echo "# who may make links"
  local link token
  for who in alice bob carol; do check "$who signs in to the dashboard" until_true 60 home_login "$who"; done
  check "bob, a member, may not invite"       test "$(api_send bob POST /v1/invites '{"unit":"todo","role":"member"}')" = 403
  check "carol may not invite without a unit" test "$(api_send carol POST /v1/invites '{"unit":""}')" = 403
  check "nor into garrison"                   test "$(api_send carol POST /v1/invites '{"unit":"garrison","role":"member"}')" = 403
  check "carol may not make password links"   test "$(api_send carol POST /v1/people/bob/reset)" = 403
  check "nor from another site's page" test "$(api_as alice /v1/invites -o /dev/null -w '%{http_code}' -H "Origin: https://hello.demo.$DOMAIN" -X POST -H 'Content-Type: application/json' -d '{"unit":""}')" = 403
  check "a wrong token opens nothing"         test "$(web -o /dev/null -w '%{http_code}' "https://garrison.$DOMAIN/join?token=$(printf '0%.0s' {1..64})")" = 404
  check "an invite's link is shown once"      test "$(api_send alice POST /v1/invites '{"unit":"","note":"once"}')" = 200
  link=$(link_of alice); token=${link##*token=}
  check "and is not on the page again"        bash -c '[ -n "$0" ] && ! grep -qF "$0" <<<"$1"' "$token" "$(api_as alice /v1/people)"
  check "it does not take a weak password"    test "$(join_post "token=$token" username=weak password=short again=short)" = 400
  check "nor someone else's username"         test "$(join_post "token=$token" username=carol "password=long-enough-pass" "again=long-enough-pass")" = 400
  check "nor the platform's account"          test "$(join_post "token=$token" "username=$ADMIN_USER" "password=long-enough-pass" "again=long-enough-pass")" = 400
  ui_run invites
  check "the feed says frank joined, invited by carol" in_feed_soon alice "" 30 "e['kind'] == 'people' and e['title'].startswith('frank joined Garrison, invited by carol')"
}
