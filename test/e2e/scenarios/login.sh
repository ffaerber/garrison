# shellcheck shell=bash
# login: people sign in through Keycloak and get exactly their rights.
section_login() {
echo "# signing in"
check "the garrison realm serves OIDC discovery" status_is 200 keycloak.garrison /realms/garrison/.well-known/openid-configuration
check "the Git server's API needs a token"   bash -c "[ \"\$(curl -s -o /dev/null -w '%{http_code}' --cacert $ETC/tls.crt --resolve git.garrison.$DOMAIN:443:127.0.0.1 https://git.garrison.$DOMAIN/v1/units)\" = 401 ]"
check "a browser opening it is sent to the app" \
  test "$(web -o /dev/null -w '%{redirect_url}' "https://git.garrison.$DOMAIN/garrison/traefik")" = "https://app.garrison.$DOMAIN/u/garrison"

echo "# roles in the Git server"
# account_is NAME KEY VALUE: the account NAME's KEY is VALUE (as Python prints it).
account_is() { [ "$(git_api "" "$api/accounts/$1" | jval "d.get('$2')")" = "$3" ]; }
check "alice's account is made from Keycloak"  until_true 120 account_is alice kind person
check "bob's too"                              until_true 60 account_is bob kind person
check "alice is a root admin"                  account_is alice root True
check "bob is not"                             account_is bob root ""
check "every system stack is a repo of the unit garrison" \
  bash -c 'for n in postgres traefik keycloak sso control-plane grafana prometheus loki; do grep -q "\"name\":\"$n\"" <<<"$0" || { echo "missing garrison/$n"; exit 1; }; done' "$(git_api "" "$api/units/garrison/repos")"
check "the traefik repo holds its stack"   test "$(git_api "" -o /dev/null -w '%{http_code}' $repo/files/kubernetes.yaml)" = 200
check "alice can administer the garrison repos"  test "$(git_api alice $repo | jval 'd["level"]')" = admin
check "alice can change a garrison repo" \
  test "$(git_post alice $repo/commits '{"branch":"main","new_branch":"smoke-'$RANDOM$RANDOM'","message":"smoke test","files":[{"path":"smoke-test.txt","content":"YWxpY2UK"}]}')" = 201
check "bob can see the garrison repos, read-only" test "$(git_api bob $repo | jval 'd["level"]')" = read
check "bob can read the system stack"      test "$(git_api bob -o /dev/null -w '%{http_code}' $repo/files/kubernetes.yaml)" = 200
check "bob cannot change a garrison repo" \
  test "$(git_post bob $repo/commits '{"branch":"main","message":"smoke test","files":[{"path":"bob-was-here.txt","content":"Ym9iCg=="}]}')" = 403
check "bob cannot change it on a new branch either" \
  test "$(git_post bob $repo/commits '{"branch":"main","new_branch":"bob","message":"smoke test","files":[{"path":"bob-was-here.txt","content":"Ym9iCg=="}]}')" = 403
check "bob's change did not land"          test "$(git_api "" -o /dev/null -w '%{http_code}' $repo/files/bob-was-here.txt)" = 404
check "bob cannot change the repo's settings" \
  test "$(git_api bob -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"description":"bob"}' $repo)" = 403
check "someone not signed in cannot read the garrison repos" bash -c "[ \"\$(curl -s -o /dev/null -w '%{http_code}' --cacert $ETC/tls.crt --resolve git.garrison.$DOMAIN:443:127.0.0.1 $repo)\" != 200 ]"
check "or clone them" bash -c "[ \"\$(curl -s -o /dev/null -w '%{http_code}' --cacert $ETC/tls.crt --resolve git.garrison.$DOMAIN:443:127.0.0.1 'https://git.garrison.$DOMAIN/garrison/traefik.git/info/refs?service=git-upload-pack')\" = 401 ]"
check "bob cannot make himself a root admin" \
  test "$(git_api bob -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d '{"name":"bob","kind":"person","root":true}' "$api/accounts/bob")" = 403
check "bob is still not"                   account_is bob root ""

echo "# the agents, in the app"
for u in alice bob; do
  check "$u signs in to the app through Keycloak" until_true 120 home_login $u
done
check "bob may talk to the operator, for all of Garrison" until_true 180 has_agent garrison/operator bob
check "and to the commander, which finds the agent for a task" has_agent garrison/commander bob
check "the agent service wants a token" \
  test "$(agents_api -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"text":"hi"}' /app/chats/1/messages)" = 401
check "it refuses a made-up token" \
  test "$(agents_api -o /dev/null -w '%{http_code}' -X POST -H 'Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln' -d '{"text":"hi"}' /app/chats/1/messages)" = 401
check "the agent service is not reachable from outside" test "$(web -o /dev/null -w '%{http_code}' "https://agents.garrison.$DOMAIN/healthz")" = 404
check "garrison has its config repo with the operator" \
  test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/repos/garrison/config/raw/agents/operator/agent.yaml")" = 200
check "the gateway is not reachable from outside" test "$(web -o /dev/null -w '%{http_code}' "https://gateway.garrison.$DOMAIN/mcp")" = 404
check "its MCP endpoint wants a token"     test "$(mcp -o /dev/null -w '%{http_code}' -X POST -d '{}')" = 401
check "it refuses a made-up token"         test "$(mcp -o /dev/null -w '%{http_code}' -X POST -H 'Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln' -d '{}')" = 401
check "it refuses identity headers"        test "$(mcp -o /dev/null -w '%{http_code}' -X POST -H 'X-Forwarded-User: alice' -H 'X-Auth-Request-User: alice' -d '{}')" = 401

echo "# roles in Grafana"
check "Grafana is healthy over valid TLS"  status_is 200 grafana.garrison /api/health 300
check "Grafana sends visitors to the Keycloak login" \
  grep -q "^https://keycloak.garrison.$DOMAIN/realms/garrison/protocol/openid-connect/auth" <<<"$(web -o /dev/null -w '%{redirect_url}' $g/login/generic_oauth)"
check "Grafana shows nothing without signing in" test "$(web -o /dev/null -w '%{http_code}' $g/api/search)" = 401
for u in alice bob; do
  sso_login "$tmp/grafana-$u.jar" "$g/login/generic_oauth" "$TEST_PASSWORD" "$tmp/grafana-$u.html" $u >/dev/null 2>&1
  check "$u signs in to Grafana through Keycloak" grep -q "\"login\":\"$u\"" <<<"$(grafana_api $u $g/api/user)"
done
check "alice is a Grafana admin"           grep -q '"isGrafanaAdmin":true'  <<<"$(grafana_api alice $g/api/user)"
check "bob is not a Grafana admin"         grep -q '"isGrafanaAdmin":false' <<<"$(grafana_api bob $g/api/user)"
check "bob is a viewer"                    grep -q '"role":"Viewer"' <<<"$(grafana_api bob $g/api/user/orgs)"
check "bob can look at dashboards"         test "$(grafana_api bob -o /dev/null -w '%{http_code}' $g/api/search)" = 200
check "bob can query metrics" \
  test "$(grafana_api bob -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"queries":[{"refId":"A","datasource":{"uid":"prometheus"},"expr":"up","instant":true}],"from":"now-5m","to":"now"}' $g/api/ds/query)" = 200
check "bob cannot create a dashboard" \
  test "$(grafana_api bob -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"dashboard":{"title":"bob"},"overwrite":false}' $g/api/dashboards/db)" = 403
check "bob cannot add a data source" \
  test "$(grafana_api bob -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"name":"bob","type":"prometheus","url":"http://example.invalid","access":"proxy"}' $g/api/datasources)" = 403
check "bob cannot make himself admin" \
  test "$(grafana_api bob -o /dev/null -w '%{http_code}' -X PATCH -H 'Content-Type: application/json' -d '{"role":"Admin"}' $g/api/org/users/2)" = 403
check "alice can create a dashboard" \
  test "$(grafana_api alice -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"dashboard":{"uid":"smoke","title":"Smoke test"},"overwrite":true}' $g/api/dashboards/db)" = 200

}
