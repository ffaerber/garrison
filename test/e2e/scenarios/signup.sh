# shellcheck shell=bash
# signup: someone from outside signs up to an app of todo whose environment
# says `signin: public` (docs/public.md): the realm public, where anyone may
# sign up with an address they confirm by mail. Mailpit, on this machine,
# is the mail server Keycloak sends through.
section_signup() {
echo "# outgoing mail, through Mailpit"
local ip shop="shop.todo" action signup jar=$tmp/stranger.jar who=stranger@example.org pw=Strang3r-pass-$RANDOM
ip=$(hostname -I | awk '{print $1}')
kubectl --namespace garrison-tests delete pod mailpit --ignore-not-found >/dev/null
kubectl --namespace garrison-tests run mailpit --image axllent/mailpit:v1.34.1 --overrides '{"spec":{"hostNetwork":true}}' >/dev/null
mailpit_up() { curl -sf -o /dev/null http://127.0.0.1:8025/api/v1/messages; }
check "Mailpit answers"                    until_true 60 mailpit_up
# What install.sh does with SMTP_* in its answers, without the rest of it.
check "Keycloak is told of it"             env DOMAIN="$DOMAIN" ADMIN_USER="$ADMIN_USER" ADMIN_EMAIL="$ADMIN_EMAIL" ETC="$ETC" \
  SMTP_HOST="$ip" SMTP_PORT=1025 SMTP_TLS=none SMTP_FROM="garrison@$DOMAIN" garrison/keycloak/configure.sh
realm() { req keycloak.garrison "https://keycloak.garrison.$DOMAIN/realms/public/.well-known/openid-configuration" | grep -q '"issuer"'; }
check "the realm public answers"           realm

echo "# an app for anyone who signs up"
printf 'entrypoint: web\nservices:\n  web: { image: "traefik/whoami:v1.12.0", port: 80 }\nenvironments:\n  main: { signin: public }\n' > "$tmp/shop.yaml"
check "alice adds shop to todo, signin: public" set_config todo stacks/shop.yaml "$tmp/shop.yaml"
# to_public: the app sends someone without a session to the realm public.
# web, not req: the redirects go to other names of the installation.
to_public() { web "https://$shop.$DOMAIN/" -L -c "$jar" -b "$jar" -o "$tmp/shop.html" -w '%{url_effective}' | grep -q "keycloak.garrison.$DOMAIN/realms/public/"; }
check "without a session, it sends her to the realm public's sign-in" until_true 300 to_public
check "which offers to sign up"            grep -q 'login-actions/registration' "$tmp/shop.html"

echo "# she signs up, confirms her address, and is in"
signup=$(grep -o 'href="[^"]*registration[^"]*"' "$tmp/shop.html" | head -1 | sed 's/^href="//; s/"$//; s/&amp;/\&/g')
case $signup in /*) signup="https://keycloak.garrison.$DOMAIN$signup" ;; esac
web -L -c "$jar" -b "$jar" -o "$tmp/form.html" "$signup"
action=$(grep -o 'action="[^"]*"' "$tmp/form.html" | head -1 | sed 's/^action="//; s/"$//; s/&amp;/\&/g')
check "the sign-up form"                   test -n "$action"
web -L -c "$jar" -b "$jar" -o "$tmp/after.html" --data-urlencode "email=$who" --data-urlencode "firstName=Stranger" \
  --data-urlencode "lastName=Outside" "$action"
check "without a password yet"             bash -c '! grep -q "name=\"password\"" "$0"' "$tmp/form.html"
check "she is asked to confirm her address" grep -qi 'verify' "$tmp/after.html"
link() { curl -sf "http://127.0.0.1:8025/api/v1/search?query=to:$who" | python3 -c '
import json,sys,urllib.request,re
m=json.load(sys.stdin)["messages"]
if not m: sys.exit(1)
body=json.load(urllib.request.urlopen("http://127.0.0.1:8025/api/v1/message/"+m[0]["ID"]))["Text"]
print(re.search(r"https://\S+action-token\S+", body).group(0))'; }
check "the mail comes, with its link"      until_true 120 link
# Since Keycloak 26.7 she sets her password once her address is confirmed,
# and is then sent on to the app.
web -L -c "$jar" -b "$jar" -o "$tmp/set.html" "$(link)"
check "the link asks her to set a password" grep -q 'name="password-new"' "$tmp/set.html"
action=$(grep -o 'action="[^"]*"' "$tmp/set.html" | head -1 | sed 's/^action="//; s/"$//; s/&amp;/\&/g')
printf "note  setting it led to %s\n" "$(web -L -c "$jar" -b "$jar" -o "$tmp/shop.html" -w "%{http_code} %{url_effective}" \
  --data-urlencode "password-new=$pw" --data-urlencode "password-confirm=$pw" "$action")"
in_shop() { web "https://$shop.$DOMAIN/" -L -c "$jar" -b "$jar" -o "$tmp/shop.html" && grep -qi "X-Auth-Request-Email: $who" "$tmp/shop.html"; }
check "the app knows her, by her address"  until_true 60 in_shop
in_shop || printf 'note  the app led to %s: %s\n' \
  "$(web "https://$shop.$DOMAIN/" -L -c "$jar" -b "$jar" -o /dev/null -w '%{http_code} %{url_effective}')" \
  "$(sed 's/<[^>]*>/ /g' "$tmp/shop.html" | tr -s ' \n' ' ' | head -c 400)"
check "with the ingress key, so it may believe it" grep -qi '^X-Garrison-Ingress: [0-9a-f]' "$tmp/shop.html"

echo "# she is not one of Garrison's people, nor they hers"
garrison_page() { web "https://app.garrison.$DOMAIN/" -L -c "$jar" -b "$jar" -o /dev/null -w '%{url_effective}' | grep -q "keycloak.garrison.$DOMAIN/realms/garrison/"; }
check "the app at app.garrison.<domain> still asks her to sign in to Garrison" garrison_page
no_account() { ! git_api "" "$api/accounts" | grep -q "\"$who\""; }
check "the Git server has no account of hers" no_account
feed alice "/api/events?limit=1" >/dev/null
alice_shop() { req "$shop" "https://$shop.$DOMAIN/" -b "$tmp/home-alice.jar" -o /dev/null -w '%{http_code} %{redirect_url}' | grep -q "realms/public\|signin.garrison.$DOMAIN"; }
check "alice's session counts nothing there" alice_shop

echo "# guarding the sign-up"
limited() {
  local i codes=
  for i in $(seq 40); do codes+=" $(req keycloak.garrison "https://keycloak.garrison.$DOMAIN/realms/public/login-actions/registration" -o /dev/null -w '%{http_code}')"; done
  grep -q 429 <<<"$codes"
}
check "many sign-ups from one address are slowed" limited
check "anyone may delete their account"   bash -c "kubectl --namespace garrison exec deployment/keycloak -- /opt/keycloak/bin/kcadm.sh get authentication/required-actions/delete_account -r public --config /tmp/kcadm.config | grep -q '\"enabled\" : true'"
kubectl --namespace garrison-tests delete pod mailpit --ignore-not-found --wait=false >/dev/null
}
