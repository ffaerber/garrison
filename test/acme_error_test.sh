#!/usr/bin/env bash
# test/acme_error_test.sh: installer/acme_error.py says why Traefik has no
# certificate, once it gave up on the platform's, and never the DNS provider's
# credentials. test/check.sh runs it.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
env=$(mktemp)
trap 'rm -f "$env"' EXIT
printf 'NAMECHEAP_API_USER=somebody\nNAMECHEAP_API_KEY=s3cr3t/key+x\n' > "$env"
why() { DOMAIN=home.test ACME_DNS_ENV=$env python3 installer/acme_error.py; }
failed=0
is() { [ "$1" = "$2" ] || { echo "FAIL  $3: got '$1', want '$2'"; failed=1; }; }
is "$(why <<<'2026-12-27T14:00:00Z INF Starting provider *acme.Provider')" "" "still trying"
is "$(why <<<'2026-12-27T14:00:00Z ERR Unable to obtain ACME certificate for domains error="no" domains=["todo.home.test","*.todo.home.test"]')" "" "a unit's certificate"
got=$(why <<'LOG'
2026-12-27T14:00:00Z INF Starting provider *acme.Provider
2026-12-27T14:01:00Z ERR Unable to obtain ACME certificate for domains error="unable to generate a certificate: Get \"https://api.example/xml?ApiKey=s3cr3t%2Fkey%2Bx&User=somebody\": denied for somebody with s3cr3t/key+x" domains=["home.test","*.home.test","*.garrison.home.test"] providerName=acme.acme
LOG
)
is "$got" 'unable to generate a certificate: Get "https://api.example/xml?...": denied for *** with ***' "its reason"
exit $failed
