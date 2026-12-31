# shellcheck shell=bash
# letsencrypt: the installation switched to certificates from an ACME
# server by DNS challenge (TLS_MODE=letsencrypt; installer/README.md, "Let's
# Encrypt"), by running the installer again. Let's Encrypt itself cannot
# reach a test VM: Pebble, its test server, stands in, with its DNS server
# (pebble-challtestsrv), where Traefik puts the challenges through lego's
# exec provider, as it would through a DNS provider's API.
#
# In two parts (PART), as the installer runs from another computer in between
# (step_letsencrypt in test/vm/steps.sh). The scenario domains starts with
# the same first part, with ACME_TEST_IP, where every name leads, and
# ACME_TEST_DNS, the name server Pebble asks, of its own.
section_letsencrypt() {
case ${PART:-} in before|after) "letsencrypt_$PART" ;; *) bad "PART is before or after the installer (test/vm/steps.sh)" ;; esac
}

letsencrypt_before() {
echo "# Pebble and its DNS server on this machine"
local data=/garrison/pool/system/traefik dir=/etc/garrison/acme-test img=ghcr.io/letsencrypt
mkdir -p "$data" "$dir"
# On the machine's network, as Traefik is. Every name is this machine; TXT
# records are what the exec script sets.
kubectl --namespace garrison-tests delete pod pebble --ignore-not-found --wait >/dev/null
# Its settings as in its image, but for the port it looks for a proof at
# (TLS-ALPN, for the units' own domains): the real one.
kubectl --namespace garrison-tests create configmap pebble --from-literal 'pebble-config.json={"pebble": {
  "listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000",
  "certificate": "test/certs/localhost/cert.pem", "privateKey": "test/certs/localhost/key.pem",
  "httpPort": 5002, "tlsPort": 443, "keyAlgorithm": "ecdsa", "retryAfter": { "authz": 3, "order": 5 },
  "profiles": { "default": { "description": "as in its image", "validityPeriod": 7776000 } } }}' \
  --dry-run=client --output yaml | kubectl apply --filename - >/dev/null
kubectl apply --filename - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: pebble, namespace: garrison-tests }
spec:
  hostNetwork: true
  automountServiceAccountToken: false
  containers:
    - name: dns
      image: $img/pebble-challtestsrv:2.10.3
      args: [-defaultIPv4, "${ACME_TEST_IP:-127.0.0.1}", -defaultIPv6, "", -dnsserver, ":8053", -management, ":8055", -http01, "", -https01, "", -tlsalpn01, "", -doh, ""]
    - name: pebble
      image: $img/pebble:2.10.3
      args: [-config, /config/pebble-config.json, -dnsserver, "${ACME_TEST_DNS:-127.0.0.1:8053}"]
      env: [{ name: PEBBLE_VA_NOSLEEP, value: "1" }, { name: PEBBLE_WFE_NONCEREJECT, value: "0" }]
      volumeMounts: [{ name: config, mountPath: /config }]
  volumes: [{ name: config, configMap: { name: pebble } }]
YAML
pebble_up() { curl -sk -o /dev/null https://localhost:14000/dir && curl -sk -o "$dir/roots.pem" https://localhost:15000/roots/0 && grep -q CERTIFICATE "$dir/roots.pem"; }
check "Pebble answers"                     until_true 300 pebble_up
dns_up() { curl -sf -o /dev/null --data '{"host":"probe.test.","value":"x"}' http://127.0.0.1:8055/set-txt; }
check "and its DNS server"                 until_true 60 dns_up
# The certificate of Pebble's own API, which Traefik's ACME client trusts.
check "the certificate of its API is here" cp /home/ubuntu/pebble.minica.pem "$data/pebble.minica.pem"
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

# Pebble's address, not localhost: it listens on IPv4 only, and Traefik
# asks localhost at ::1. Its certificate names 127.0.0.1 too. The files are
# beside the answers, on the computer the installer runs on.
printf 'TLS_MODE=letsencrypt\nACME_DNS_PROVIDER=exec\nACME_DNS_ENV=acme-dns.env\nACME_SERVER=https://127.0.0.1:14000/dir\nACME_ROOTS=roots.pem\nACME_DNS_RESOLVERS=127.0.0.1:8053\nACME_DNS_CHECKS=off\n' > "$dir/answers.env"
}

letsencrypt_after() {
local data=/garrison/pool/system/traefik dir=/etc/garrison/acme-test
echo "# what the installer changed"
check "install.env says so"                grep -qx 'TLS_MODE=letsencrypt' /etc/garrison/install.env
check "what the installation trusts holds Pebble's root" grep -qF "$(sed -n 2p "$dir/roots.pem")" "$TRUST"
check "the DNS provider's credentials are a Secret" kubectl --namespace garrison get secret acme-dns
check "the installer's pod is gone"        until_true 120 bash -c '! kubectl get namespace garrison-installer >/dev/null 2>&1'

# issuer HOST: the issuer of the certificate Traefik serves for HOST.
issuer() { openssl s_client -connect 127.0.0.1:443 -servername "$1" </dev/null 2>/dev/null | openssl x509 -noout -issuer; }
# has_name HOST NAME: that certificate is for NAME too.
has_name() { openssl s_client -connect 127.0.0.1:443 -servername "$1" </dev/null 2>/dev/null | openssl x509 -noout -ext subjectAltName | grep -qF "DNS:$2"; }
from_pebble() { issuer "$1" | grep -q Pebble; }
check "Traefik serves the platform's names with Pebble's certificate" until_true 300 from_pebble "git.garrison.$DOMAIN"
check "one for the domain and *.domain"    has_name "git.garrison.$DOMAIN" "*.$DOMAIN"
check "which is verified with what the installation trusts" test "$(curl -sS -o /dev/null -w '%{http_code}' --cacert "$TRUST" --resolve "git.garrison.$DOMAIN:443:127.0.0.1" "https://git.garrison.$DOMAIN/v1/health")" = 200
check "todo's apps get the unit's, from Pebble too" until_true 300 from_pebble "web.todo.$DOMAIN"
check "for todo.domain and *.todo.domain"  has_name "web.todo.$DOMAIN" "*.todo.$DOMAIN"
check "Traefik keeps them"                 test -s "$data/acme.json"
check "asked without a name, it serves the installation's own (joining)" bash -c "openssl s_client -connect 127.0.0.1:443 -noservername </dev/null 2>/dev/null | openssl x509 -noout -issuer | grep -q 'Garrison CA'"

# The machine's containerd pulls from the registry at its public name, which has
# Pebble's certificate now.
pulls() {
  local image; image=$(kubectl --namespace garrison get deployment deployer --output 'jsonpath={.spec.template.spec.containers[0].image}')
  kubectl --namespace garrison delete pod pull-test --ignore-not-found --wait >/dev/null
  kubectl apply --filename - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: pull-test, namespace: garrison }
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  imagePullSecrets: [{ name: registry-pull }]
  containers: [{ name: pull, image: "$image", imagePullPolicy: Always, command: [/bin/true] }]
YAML
  # Always asks the registry, though the machine has the layers.
  kubectl --namespace garrison wait --for=jsonpath='{.status.containerStatuses[0].imageID}' pod/pull-test --timeout 120s
}
check "the machine pulls from the registry, whose certificate is Pebble's now" pulls
kubectl --namespace garrison delete pod pull-test --ignore-not-found --wait=false >/dev/null

echo "# everything still works"
rm -f "$tmp/home-alice.jar"
me() { grep -q '"person":"alice"' <<<"$(api_as alice /v1/me)" || { rm -f "$tmp/home-alice.jar"; return 1; }; }
check "alice signs in; the API names her"  until_true 300 me
# The deployer, restarted with the new mode, deployed todo again: its
# ingress asks Traefik's resolver.
resolver() { [ "$(kubectl --namespace app-todo-web get ingress --output 'jsonpath={.items[0].metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.tls\.certresolver}')" = acme ]; }
check "the deployer deploys todo again, asking for it" until_true 300 resolver
check "todo answers, verified"             bash -c "[ \"\$(curl -sS -o /dev/null -w '%{http_code}' --cacert $TRUST --resolve web.todo.$DOMAIN:443:127.0.0.1 https://web.todo.$DOMAIN/)\" != 000 ]"
kubectl --namespace garrison-tests delete pod pebble --ignore-not-found --wait=false >/dev/null
}
