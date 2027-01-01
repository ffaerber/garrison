# shellcheck shell=bash
# domains: two domains of todo's own (docs/domains.md): firstdomain.test for
# its app game, seconddomain.test for the whole unit. Asked for on the Apps
# page, approved, the DNS records set, and Garrison does the rest: the
# certificates, the addresses, the sign-in there. No agents.
#
# Nobody sells .test: a DNS server on the machine (CoreDNS) holds both
# domains' records, as where they were bought would, and Pebble stands in for
# Let's Encrypt, which asks for its proof at the domains themselves
# (TLS-ALPN). In two parts (PART), as in the scenario letsencrypt, whose
# first part this one's is.
section_domains() {
case ${PART:-} in before|after) "domains_$PART" ;; *) bad "PART is before or after the installer (test/vm/steps.sh)" ;; esac
}

zones=/var/tmp/garrison-zones
# zone DOMAIN RECORD...: what is set where DOMAIN was bought.
zone() {
  local d=$1; shift
  mkdir -p "$zones"
  { printf '$ORIGIN %s.\n$TTL 1\n@ IN SOA ns admin %s 5 5 5 1\n@ IN NS ns\n' "$d" "$(date +%s)"; [ $# = 0 ] || printf '%s\n' "$@"; } > "$zones/.$d"
  chmod 644 "$zones/.$d"; mv "$zones/.$d" "$zones/$d"
}

domains_before() {
local ip image
ip=$(hostname -I | cut -d' ' -f1)
# shellcheck source=test/e2e/scenarios/letsencrypt.sh
. test/e2e/scenarios/letsencrypt.sh
ACME_TEST_IP=$ip ACME_TEST_DNS=127.0.0.1:8054 letsencrypt_before
echo "# where the two domains were bought"
zone firstdomain.test
zone seconddomain.test "@ IN A 192.0.2.7" "* IN A 192.0.2.7"
image=$(kubectl --namespace kube-system get deployment coredns --output 'jsonpath={.spec.template.spec.containers[0].image}')
kubectl --namespace garrison-tests create configmap dns --from-literal "Corefile=
firstdomain.test:8054 {
  file /zones/firstdomain.test {
    reload 2s
  }
}
seconddomain.test:8054 {
  file /zones/seconddomain.test {
    reload 2s
  }
}
.:8054 {
  forward . 127.0.0.1:8053
}" --dry-run=client --output yaml | kubectl apply --filename - >/dev/null
kubectl --namespace garrison-tests delete pod dns --ignore-not-found --wait >/dev/null
kubectl apply --filename - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: dns, namespace: garrison-tests }
spec:
  hostNetwork: true
  automountServiceAccountToken: false
  containers:
    - name: dns
      image: $image
      args: [-conf, /config/Corefile]
      volumeMounts: [{ name: config, mountPath: /config }, { name: zones, mountPath: /zones, readOnly: true }]
  volumes:
    - { name: config, configMap: { name: dns } }
    - { name: zones, hostPath: { path: /var/lib/garrison-tests/tmp/garrison-zones } }
YAML
check "their DNS server runs"              kubectl --namespace garrison-tests wait --for=condition=Ready pod/dns --timeout 120s
printf 'DOMAINS_DNS=%s:8054\n' "$ip" >> /etc/garrison/acme-test/answers.env
}

domains_after() {
local ip old="https://game.todo.$DOMAIN" first=https://firstdomain.test second=https://seconddomain.test jar=$tmp/own.jar n link
ip=$(hostname -I | cut -d' ' -f1)
# status URL [CURL...]: the status of a request without following it.
status() { web -o "$tmp/own.html" -w '%{http_code}' "$@"; }
# leads URL [CURL...]: where its answer sends the browser.
leads() { web -o /dev/null -w '%{redirect_url}' "$@"; }
# domain NAME EXPRESSION: whether the page's entry d of the domain has it.
domain() { api_as alice /v1/domains | python3 -c 'import json,sys
d=next((d for d in json.load(sys.stdin)["domains"] if d["domain"]==sys.argv[1]), None)
sys.exit(0 if (d is not None and eval(sys.argv[2])) else 1)' "$1" "$2"; }
no_domain() { api_as alice /v1/domains | python3 -c 'import json,sys; sys.exit(0 if all(d["domain"]!=sys.argv[1] for d in json.load(sys.stdin)["domains"]) else 1)' "$1"; }
# decided N: change N of todo's config is approved and merged.
decided() {
  local cfg=$api/repos/todo/config i
  [ "$(approve "" "$cfg" "$1")" = 201 ] || return 1
  for i in $(seq 60); do [ "$(merge_at alice "$cfg" "$1")" = 200 ] && return 0; sleep 2; done
  return 1
}

echo "# an app with a back end of its own address"
rm -f "$tmp/home-alice.jar"
printf 'entrypoint: web\nservices:\n  web: { image: "traefik/whoami:v1.12.0", port: 80, env: { MY_URL: "{{url}}" } }\n  echo: { image: "traefik/whoami:v1.12.0", port: 80, public: echo }\nenvironments:\n  main: { private: true }\n' > "$tmp/game.yaml"
check "alice adds game to todo"            set_config todo stacks/game.yaml "$tmp/game.yaml"
closed() { [ "$(status "$old/")" = 302 ]; }
check "it asks for a sign-in"              until_true 300 closed

echo "# asked for"
check "a domain below Garrison's own is refused" test "$(api_send alice POST /v1/domains "$(json_obj unit=todo "domain=shop.$DOMAIN" app=game)")" = 400
check "alice proposes firstdomain.test for game" test "$(api_send alice POST /v1/domains "$(json_obj unit=todo domain=https://FirstDomain.test/ app=game)")" = 200
n=$(api_answer alice change)
check "as a change, which is approved and merged" decided "$n"
check "Garrison sees that there is no record yet" until_true 120 domain firstdomain.test 'd["state"]=="missing" and not d["live"]'
check "and says which to set"              domain firstdomain.test "{'name':'firstdomain.test','type':'A','to':'$ip'} in d['records'] and any(r['name']=='echo.firstdomain.test' and r['type']=='CNAME' for r in d['records'])"
check "the app stays where it is"          test "$(status "$old/")" = 302
UI_PART=ask ui_run domains
n=$(git_api "" "$api/repos/todo/config/changes?state=open" | jval 'max(c["number"] for c in d if c["author"]=="alice")')
check "her change for the whole unit is approved and merged" decided "$n"
check "seconddomain.test leads elsewhere, and Garrison says where" until_true 120 domain seconddomain.test 'd["state"]=="elsewhere" and "192.0.2.7" in d["detail"]'

echo "# the records are set"
zone firstdomain.test "@ IN A $ip" "echo IN CNAME firstdomain.test."
zone seconddomain.test "@ IN A $ip" "* IN CNAME seconddomain.test."
check "Garrison sees the first by itself"  until_true 420 domain firstdomain.test 'd["live"] and d["state"]=="right"'
check "and the second"                     until_true 420 domain seconddomain.test 'd["live"] and d["state"]=="right"'

echo "# the certificates, by proof at the domains themselves"
issuer() { openssl s_client -connect 127.0.0.1:443 -servername "$1" </dev/null 2>/dev/null | openssl x509 -noout -issuer; }
proven() { issuer "$1" | grep -q Pebble && [ "$(status "https://$1/")" != 000 ]; }
for n in firstdomain.test echo.firstdomain.test seconddomain.test; do
  check "$n has one, verified"             until_true 300 proven "$n"
done
check "the old address of the page leads to the new" bash -c "[ '$(leads "$old/a/b?c=1")' = '$first/a/b?c=1' ]"
check "todo's own page too"                bash -c "[ '$(leads "https://todo.$DOMAIN/")' = '$second/' ]"
check "the back end's old address stays"   bash -c "[[ '$(leads "https://echo.todo.$DOMAIN/")' != *firstdomain* ]]"

own_url() { kubectl --namespace app-todo-game get deployment web --output 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="MY_URL")].value}' | grep -q '^https://firstdomain.test'; }
check "the app is told its new address"    until_true 120 own_url

echo "# signing in there"
# The door sends only who opens a page to the sign-in, never a page's call.
as_alice() { sso_login "$jar" "$first/" "$TEST_PASSWORD" "$tmp/own-alice.html" alice >/dev/null && grep -qi '^X-Auth-Request-Preferred-Username: alice' "$tmp/own-alice.html"; }
check "alice signs in at firstdomain.test, and the app knows her" until_true 60 as_alice
knows() { web -L -H 'Accept: text/html' -b "$jar" -c "$jar" -o "$tmp/own.html" "$1" && grep -qi '^X-Auth-Request-Preferred-Username: alice' "$tmp/own.html"; }
there() { [ "$(status -b "$jar" "$first/")" = 200 ] && [ "$(status -b "$jar" https://echo.firstdomain.test/)" = 200 ]; }
check "she stays signed in, at its back end too" there
check "the old address brings her there, signed in" knows "$old/"
check "a page's call without a sign-in gets 401, not a form" test "$(status -H 'Accept: application/json' -H 'Sec-Fetch-Mode: cors' -H 'Sec-Fetch-Dest: empty' "$first/")" = 401
web -H 'X-Auth-Request-Preferred-Username: alice' -b '_garrison_door_people=AAAAAAAAAAAAAAAAAAAAAA' -o "$tmp/forged" -w '%{http_code}' "$first/" > "$tmp/forged.code"
check "a made-up cookie and name open nothing" test "$(cat "$tmp/forged.code")" != 200

echo "# a guest"
check "alice makes a link"                 test "$(api_send alice POST /v1/apps/todo/game.todo/links '{"days":1}')" = 200
link=$(api_answer alice link)
check "to the new address"                 bash -c "[[ '$link' == $first/.garrison/link/* ]]"
guest() { web -L -c "$tmp/own-guest.jar" -b "$tmp/own-guest.jar" -o "$tmp/own-guest" "$1" && grep -qiE '^X-Auth-Request-Preferred-Username: guest-[0-9a-f]+' "$tmp/own-guest"; }
check "a friend opens it and is in"        guest "$link"
check "at the back end too"                guest https://echo.firstdomain.test/
check "the same link at the old address leads there" guest "${link/#$first/$old}"
check "but not at the unit's page"         test "$(status -b "$tmp/own-guest.jar" "$second/")" != 200

KEEP_OUT=1 UI_PART=after ui_run domains

echo "# given up"
check "alice gives firstdomain.test up"    test "$(api_send alice DELETE /v1/domains/todo/firstdomain.test)" = 200
n=$(api_answer alice change)
check "approved and merged"                decided "$n"
check "it is off the list"                 until_true 120 no_domain firstdomain.test
back() { [[ "$(leads "$old/")" != *firstdomain.test* ]] && [ "$(status "$first/")" = 404 ]; }
check "the app no longer answers there"    until_true 300 back
kubectl --namespace garrison-tests delete pod pebble dns --ignore-not-found --wait=false >/dev/null
}
