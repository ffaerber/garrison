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
# Both run as the host's processes, not in Docker: the installer restarts
# Docker when the trusted roots change, and Pebble started again would
# have new roots. Their images hold one static binary each, /app.
# unpack IMAGE DIR: the image's files into DIR.
unpack() { local c; c=$(docker create "$1") && mkdir -p "$2" && docker export "$c" | tar -x -C "$2"; docker rm "$c" >/dev/null; }
systemctl stop garrison-test-pebble garrison-test-pebble-dns >/dev/null 2>&1 || true
unpack "$img/pebble-challtestsrv:2.10.3" "$dir/dns"
unpack "$img/pebble:2.10.3" "$dir/pebble"
# Every name is this machine; TXT records are what the exec script sets.
systemd-run --quiet --unit garrison-test-pebble-dns "$dir/dns/app" \
  -defaultIPv4 127.0.0.1 -defaultIPv6 "" -dnsserver :8053 -management :8055 -http01 "" -https01 "" -tlsalpn01 "" -doh ""
systemd-run --quiet --unit garrison-test-pebble --working-directory "$dir/pebble" \
  --setenv PEBBLE_VA_NOSLEEP=1 --setenv PEBBLE_WFE_NONCEREJECT=0 \
  "$dir/pebble/app" -config test/config/pebble-config.json -dnsserver 127.0.0.1:8053
pebble_up() { curl -sk -o /dev/null https://localhost:14000/dir && curl -sk -o "$dir/roots.pem" https://localhost:15000/roots/0 && grep -q CERTIFICATE "$dir/roots.pem"; }
check "Pebble answers"                     until_true 120 pebble_up
dns_up() { curl -sf -o /dev/null --data '{"host":"probe.test.","value":"x"}' http://127.0.0.1:8055/set-txt; }
check "and its DNS server"                 until_true 60 dns_up
# The certificate of Pebble's own API, which Traefik's ACME client trusts.
cp "$dir/pebble/test/certs/pebble.minica.pem" "$data/pebble.minica.pem"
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
# Pebble's address, not localhost: it listens on IPv4 only, and Traefik
# asks localhost at ::1. Its certificate names 127.0.0.1 too.
{ cat test/answers/selfsigned.env
  printf 'TLS_MODE=letsencrypt\nACME_DNS_PROVIDER=exec\nACME_DNS_ENV=%s\nACME_SERVER=https://127.0.0.1:14000/dir\nACME_ROOTS=%s\nACME_DNS_RESOLVERS=127.0.0.1:8053\nACME_DNS_CHECKS=off\n' "$dir/dns.env" "$dir/roots.pem"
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
check "Traefik serves the platform's names with Pebble's certificate" until_true 300 from_pebble "git.garrison.$DOMAIN"
check "one for the domain and *.domain"    has_name "git.garrison.$DOMAIN" "*.$DOMAIN"
check "which is verified with what the installation trusts" test "$(curl -sS -o /dev/null -w '%{http_code}' --cacert "$TRUST" --resolve "git.garrison.$DOMAIN:443:127.0.0.1" "https://git.garrison.$DOMAIN/v1/health")" = 200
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
systemctl stop garrison-test-pebble garrison-test-pebble-dns >/dev/null 2>&1 || true
}
