# Runs inside the Keycloak container, after kcadm has been logged in.
set -euo pipefail
realm=garrison
kc() { /opt/keycloak/bin/kcadm.sh "$@" --config /tmp/kcadm.config; }
id_of() { kc get "$1" -r "$realm" "${@:2}" --fields id --format csv --noquotes; }

kc get "realms/$realm" >/dev/null 2>&1 ||
  kc create realms -s "realm=$realm" -s enabled=true -s "displayName=Garrison" >/dev/null
# Sessions last as long as people stay signed in to the apps: the sign-in
# keeps a person signed in for weeks and refreshes their token for the
# agents with the session's refresh token. With Keycloak's default of 30
# minutes idle, the agents refused anyone back from a break ("a Keycloak
# access token is required") while the app still showed them signed in.
kc update "realms/$realm" -s ssoSessionIdleTimeout=604800 -s ssoSessionMaxLifespan=2592000

# Root admins: the people who may change the platform itself.
[ -n "$(id_of groups -q search=root-admins -q exact=true)" ] ||
  kc create groups -r "$realm" -s name=root-admins >/dev/null
group=$(id_of groups -q search=root-admins -q exact=true)

# has_mapper NAME: the client $id has the mapper NAME. The list is read whole:
# grep -q would close the pipe at its hit, and pipefail call it a miss.
has_mapper() {
  local names
  names=$(kc get "clients/$id/protocol-mappers/models" -r "$realm" --fields name --format csv --noquotes)
  grep -qx -- "$1" <<<"$names"
}

# client ID SECRET_NAME REDIRECT_URI
# Each client's tokens carry the person's groups in a `groups` claim. After
# signing out, a client may send people back to any of its redirect URIs.
client() {
  local id args
  args=(-s "clientId=$1" -s enabled=true -s publicClient=false -s standardFlowEnabled=true
        -s directAccessGrantsEnabled=false -s "secret=$(<"/run/secrets/$2")" -s "redirectUris=[\"$3\"]"
        -s 'attributes."post.logout.redirect.uris"=+')
  id=$(id_of clients -q "clientId=$1")
  if [ -z "$id" ]; then
    kc create clients -r "$realm" "${args[@]}" >/dev/null
    id=$(id_of clients -q "clientId=$1")
  else
    kc update "clients/$id" -r "$realm" "${args[@]}"
  fi
  if ! has_mapper groups; then
    kc create "clients/$id/protocol-mappers/models" -r "$realm" -s name=groups -s protocol=openid-connect \
      -s protocolMapper=oidc-group-membership-mapper -s 'config."claim.name"=groups' -s 'config."full.path"=false' \
      -s 'config."id.token.claim"=true' -s 'config."access.token.claim"=true' -s 'config."userinfo.token.claim"=true' >/dev/null
  fi
}
client sso   sso-oidc-secret   "https://sso.garrison.$DOMAIN/oauth2/callback"
client grafana grafana-oidc-secret "https://grafana.garrison.$DOMAIN/login/generic_oauth"
# Clients of what Garrison no longer has: Open WebUI, the chat before the
# app's; Gitea, before Garrison's own Git server.
for old in openwebui gitea; do
  if id=$(id_of clients -q "clientId=$old") && [ -n "$id" ]; then kc delete "clients/$id" -r "$realm"; fi
done

# audience CLIENT AUDIENCE: CLIENT's access tokens also name AUDIENCE.
audience() {
  local id
  id=$(id_of clients -q "clientId=$1")
  has_mapper "audience-$2" ||
    kc create "clients/$id/protocol-mappers/models" -r "$realm" -s "name=audience-$2" -s protocol=openid-connect \
      -s protocolMapper=oidc-audience-mapper -s "config.\"included.client.audience\"=$2" \
      -s 'config."access.token.claim"=true' -s 'config."id.token.claim"=false' >/dev/null
}
# The sign-in's tokens, which the app's chats pass on to the agents, count at
# the login proxy too: an agent's browser, acting for the person who asked,
# shows the apps behind the sign-in as them. Keycloak names a client as their
# audience only when told to.
audience sso sso

# The first admin. The password is set once; a later change by the person is kept.
user=$(id_of users -q "username=$ADMIN_USER" -q exact=true)
if [ -z "$user" ]; then
  kc create users -r "$realm" -s "username=$ADMIN_USER" -s "email=$ADMIN_EMAIL" -s emailVerified=true \
    -s enabled=true -s "firstName=$ADMIN_USER" -s lastName=Admin >/dev/null
  kc set-password -r "$realm" --username "$ADMIN_USER" --new-password "$(</run/secrets/admin-password)"
  user=$(id_of users -q "username=$ADMIN_USER" -q exact=true)
fi
kc update "users/$user/groups/$group" -r "$realm" -s "realm=$realm" -s "userId=$user" -s "groupId=$group" -n

# smtp: the realm's outgoing mail, from install.env's SMTP_*; none without
# SMTP_HOST.
smtp() {
  if [ -z "${SMTP_HOST:-}" ]; then
    kc update "realms/$realm" -s 'smtpServer={}'
    return
  fi
  local auth=false
  [ -z "${SMTP_USER:-}" ] || auth=true
  kc update "realms/$realm" -s "smtpServer.host=$SMTP_HOST" -s "smtpServer.port=$SMTP_PORT" \
    -s "smtpServer.from=$SMTP_FROM" -s "smtpServer.fromDisplayName=Garrison ($DOMAIN)" \
    -s "smtpServer.starttls=$([ "$SMTP_TLS" = starttls ] && echo true || echo false)" \
    -s "smtpServer.ssl=$([ "$SMTP_TLS" = ssl ] && echo true || echo false)" \
    -s "smtpServer.auth=$auth" -s "smtpServer.user=${SMTP_USER:-}" -s "smtpServer.password=$(</run/secrets/smtp-password)"
}
smtp

# ---------- the realm public ----------
# Anyone may sign up here, for the apps whose environment asks for it
# (signin: public; docs/public.md). Its people are not Garrison's: they
# never reach the Git server, the agents, the units or the app, which know only the
# realm garrison. A sign-up confirms its address by mail, so without
# outgoing mail nobody can sign up; a forgotten password is reset by mail;
# anyone may delete their account in Keycloak's account page.
realm=public
kc get "realms/$realm" >/dev/null 2>&1 ||
  kc create realms -s "realm=$realm" -s enabled=true -s "displayName=$DOMAIN" >/dev/null
mail=false
[ -z "${SMTP_HOST:-}" ] || mail=true
# Guessing passwords: ten tries, then a growing wait.
kc update "realms/$realm" -s "registrationAllowed=$mail" -s "verifyEmail=$mail" -s "resetPasswordAllowed=$mail" \
  -s registrationEmailAsUsername=true -s loginWithEmailAllowed=true -s duplicateEmailsAllowed=false -s rememberMe=true \
  -s bruteForceProtected=true -s permanentLockout=false -s failureFactor=10
smtp
kc update authentication/required-actions/delete_account -r "$realm" -s enabled=true
kc add-roles -r "$realm" --rname "default-roles-$realm" --cclientid account --rolename delete-account
client sso-public sso-public-oidc-secret "https://signin.garrison.$DOMAIN/oauth2/callback"
