# shellcheck shell=bash
# letsencrypt: the installation switched to certificates from an ACME
# server by DNS challenge (TLS_MODE=letsencrypt; docs/install.md, "Let's
# Encrypt"), by running the installer again. Let's Encrypt itself cannot
# reach a test VM: Pebble, its test server, stands in, with its DNS server
# (pebble-challtestsrv), where Traefik puts the challenges through lego's
# exec provider, as it would through a DNS provider's API.
section_letsencrypt() {
echo "# Pebble and its DNS server on this machine"
local data=/garrison/system/traefik dir=/etc/garrison/acme-test img=ghcr.io/letsencrypt
mkdir -p "$data" "$dir"
docker rm -f pebble pebble-dns >/dev/null 2>&1 || true
# Every name is this machine; TXT records are what the exec script sets.
docker run -d --name pebble-dns --network host "$img/pebble-challtestsrv:2.10.3" \
  -defaultIPv4 127.0.0.1 -defaultIPv6 "" -dns01 :8053 -management :8055 -http01 "" -https01 "" -tlsalpn01 "" -doh "" >/dev/null
# Its test settings, but on every address: Traefik asks localhost, which
# is ::1 first, and the image's settings listen on IPv4 only.
cat > "$dir/pebble.json" <<'JSON'
{ "pebble": { "listenAddress": ":14000", "managementListenAddress": ":15000",
  "certificate": "test/certs/localhost/cert.pem", "privateKey": "test/certs/localhost/key.pem",
  "httpPort": 5002, "tlsPort": 5001, "ocspResponderURL": "", "externalAccountBindingRequired": false,
  "keyAlgorithm": "ecdsa", "profiles": { "default": { "description": "default", "validityPeriod": 7776000 } } } }
JSON
docker run -d --name pebble --network host -e PEBBLE_VA_NOSLEEP=1 -e PEBBLE_WFE_NONCEREJECT=0 -v "$dir/pebble.json:/pebble.json:ro" \
  "$img/pebble:2.10.3" -config /pebble.json -dnsserver 127.0.0.1:8053 >/dev/null
pebble_up() { curl -sk -o /dev/null https://localhost:14000/dir && curl -sk -o "$dir/roots.pem" https://localhost:15000/roots/0 && grep -q CERTIFICATE "$dir/roots.pem"; }
check "Pebble answers"                     until_true 120 pebble_up
# The certificate of Pebble's own API, which Traefik's ACME client trusts.
docker cp pebble:/test/certs/pebble.minica.pem "$data/pebble.minica.pem"
# lego's exec provider: present or cleanup FQDN VALUE.
cat > "$data/challtest.sh" <<'SH'
#!/bin/sh
case $1 in
  present) wget -q -O /dev/null --post-data "{\"host\":\"$2\",\"value\":\"$3\"}" http://127.0.0.1:8055/set-txt ;;
  cleanup) wget -q -O /dev/null --post-data "{\"host\":\"$2\"}" http://127.0.0.1:8055/clear-txt ;;
esac
SH
chmod 755 "$data/challtest.sh"
printf 'EXEC_PATH=/data/challtest.sh\nEXEC_POLLING_INTERVAL=2\nEXEC_PROPAGATION_TIMEOUT=60\nLEGO_CA_CERTIFICATES=/data/pebble.minica.pem\n' > "$dir/dns.env"
chmod 600 "$dir/dns.env"

echo "# the installer, again, with Let's Encrypt (Pebble)"
{ cat test/answers/selfsigned.env
  printf 'TLS_MODE=letsencrypt\nACME_DNS_PROVIDER=exec\nACME_DNS_ENV=%s\nACME_SERVER=https://localhost:14000/dir\nACME_ROOTS=%s\nACME_DNS_RESOLVERS=127.0.0.1:8053\nACME_DNS_CHECKS=off\n' "$dir/dns.env" "$dir/roots.pem"
} > "$dir/answers.env"
check "it runs through"                    bash -c "./install.sh --answers $dir/answers.env > $tmp/install.log 2>&1 || { tail -20 $tmp/install.log; exit 1; }"
check "install.env says so"                grep -qx 'TLS_MODE=letsencrypt' /etc/garrison/install.env
check "what the installation trusts holds Pebble's root" grep -qF "$(sed -n 2p "$dir/roots.pem")" "$TRUST"
check "the DNS provider's credentials are a Secret" kubectl --namespace garrison get secret acme-dns

# issuer HOST: the issuer of the certificate Traefik serves for HOST.
issuer() { openssl s_client -connect 127.0.0.1:443 -servername "$1" </dev/null 2>/dev/null | openssl x509 -noout -issuer; }
# has_name HOST NAME: that certificate is for NAME too.
has_name() { openssl s_client -connect 127.0.0.1:443 -servername "$1" </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName | grep -qF "DNS:$2"; }
from_pebble() { issuer "$1" | grep -q Pebble; }
check "Traefik serves the platform's names with Pebble's certificate" until_true 300 from_pebble "git.$DOMAIN"
check "one for the domain and *.domain"    has_name "git.$DOMAIN" "*.$DOMAIN"
check "which is verified with what the installation trusts" test "$(curl -sS -o /dev/null -w '%{http_code}' --cacert "$TRUST" --resolve "git.$DOMAIN:443:127.0.0.1" "https://git.$DOMAIN/api/healthz")" = 200
check "todo's apps get the unit's, from Pebble too" until_true 300 from_pebble "todo.todo.$DOMAIN"
check "for todo.domain and *.todo.domain"  has_name "todo.todo.$DOMAIN" "*.todo.$DOMAIN"
check "Traefik keeps them"                 test -s "$data/acme.json"
check "asked without a name, it serves the installation's own (joining)" bash -c "openssl s_client -connect 127.0.0.1:443 -noservername </dev/null 2>/dev/null | openssl x509 -noout -issuer | grep -q 'Garrison CA'"

echo "# everything still works"
rm -f "$tmp/home-alice.jar"
me() { grep -q '"person":"alice"' <<<"$(api_as alice /v1/me)" || { rm -f "$tmp/home-alice.jar"; return 1; }; }
check "alice signs in; the API names her"  until_true 300 me
# The deployer, restarted with the new mode, deployed todo again: its
# ingress asks Traefik's resolver.
resolver() { [ "$(kubectl --namespace app-todo-todo get ingress --output 'jsonpath={.items[0].metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.tls\.certresolver}')" = acme ]; }
check "the deployer deploys todo again, asking for it" until_true 300 resolver
check "todo answers, verified"             bash -c "[ \"\$(curl -sS -o /dev/null -w '%{http_code}' --cacert $TRUST --resolve todo.todo.$DOMAIN:443:127.0.0.1 https://todo.todo.$DOMAIN/)\" != 000 ]"
docker rm -f pebble pebble-dns >/dev/null 2>&1 || true
}
