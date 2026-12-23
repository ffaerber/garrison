#!/usr/bin/env bash
# Garrison installer. See docs/spec.md, "Installation".
#
#   sudo ./install.sh --answers FILE [--name NAME]
#                                      NAME: this machine's name (catterick), its
#                                      host name too; by default its host name
#   sudo ./install.sh --join-command   on this machine: how another one joins
#   sudo ./install.sh --join ...       on another machine (installer/join.sh, docs/nodes.md)
#
# Safe to run again: every step checks what already exists.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
case ${1:-} in --join|--join-command) exec "$ROOT/installer/join.sh" "$@" ;; esac
ETC=/etc/garrison
POOL=garrison

say()  { printf '\n==> [%dm%02ds] %s\n' $((SECONDS / 60)) $((SECONDS % 60)) "$*"; }
fail() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

# ---------- arguments and answers ----------
ANSWERS= NAME_ARG=
while [ $# -gt 0 ]; do
  case $1 in
    --answers) ANSWERS=${2:-}; shift 2 ;;
    --name)    NAME_ARG=${2:-}; shift 2 ;;
    *) fail "unknown argument: $1" ;;
  esac
done

[ "$(id -u)" = 0 ] || fail "run as root (sudo)"
. /etc/os-release
[ "${ID:-}" = ubuntu ] || fail "only Ubuntu is supported"
# Without an answers file, the setup screen asks for them on the console
# (installer/setup.sh), as Proxmox's installer does.
if [ -z "$ANSWERS" ]; then
  [ -t 0 ] || fail "pass --answers FILE (see test/answers), or run on a terminal for the setup screen"
  mkdir -p /etc/garrison && chmod 700 /etc/garrison
  ANSWERS=/etc/garrison/answers.env
  bash "$ROOT/installer/setup.sh" --out "$ANSWERS" || fail "the setup was left; nothing was changed"
fi
[ -r "$ANSWERS" ] || fail "cannot read answers file $ANSWERS"

DOMAIN= TLS_MODE=selfsigned ADMIN_USER=admin ADMIN_EMAIL= ADMIN_PASSWORD= POOL_DEVICE= POOL_SIZE=20G REGISTRY_MIRROR=
# POOL_ERASE: POOL_DEVICE's stable name, typed in the setup screen to erase
# what it holds; without it, a disk that holds anything is not used.
POOL_ERASE=
# Let's Encrypt (TLS_MODE=letsencrypt), by DNS challenge, through Traefik
# (garrison/traefik): ACME_DNS_PROVIDER is the DNS provider's name as
# Traefik knows it (e.g. namecheap), ACME_DNS_ENV a file of its credentials
# as KEY=VALUE lines, which becomes the Secret acme-dns. ACME_SERVER is the
# ACME directory, Let's Encrypt's by default; ACME_ROOTS a file of the root
# certificates it issues under, if not Let's Encrypt's (a test's Pebble);
# ACME_DNS_RESOLVERS name servers (host:port, comma-separated) to check the
# challenge with; ACME_DNS_CHECKS=off skips that check (a test's DNS server
# answers no SOA); ACME_EMAIL the account's, the admin's by default.
ACME_DNS_PROVIDER= ACME_DNS_ENV= ACME_SERVER= ACME_ROOTS= ACME_DNS_RESOLVERS= ACME_DNS_CHECKS= ACME_EMAIL=
# Outgoing mail, for Keycloak: the public realm's sign-ups confirm their
# address, and anyone there may reset a forgotten password. SMTP_TLS is
# starttls, ssl or none; SMTP_PASSWORD is kept only as the Secret
# smtp-password. Without SMTP_HOST, Garrison sends no mail.
SMTP_HOST= SMTP_PORT=587 SMTP_FROM= SMTP_USER= SMTP_PASSWORD= SMTP_TLS=starttls
# MACHINE_NAME: this machine's name, as --name gives it (the flag wins).
MACHINE_NAME=
# The LLM: optional. Without it, the setup in the browser adds the providers.
LLM_BASE_URL= LLM_MODEL= LLM_API_KEY= TIMEZONE=
# SCAN_IMAGES: what runs is looked through for known vulnerabilities once a
# day, which takes about 4 GB on the system disk; off: only when asked.
SCAN_IMAGES=on
# shellcheck disable=SC1090
. "$ANSWERS"
# The time zone routines' schedules are read in; the machine's by default.
[ -n "$TIMEZONE" ] || TIMEZONE=$(timedatectl show -p Timezone --value 2>/dev/null || true)
[ -n "$TIMEZONE" ] || TIMEZONE=UTC
[ -z "$NAME_ARG" ] || MACHINE_NAME=$NAME_ARG
[ -n "$DOMAIN" ] || fail "answers file must set DOMAIN"
[ -n "$ADMIN_EMAIL" ] || ADMIN_EMAIL="$ADMIN_USER@$DOMAIN"
[ -n "$SMTP_FROM" ] || SMTP_FROM="garrison@$DOMAIN"
case $SCAN_IMAGES in on|off) ;; *) fail "unknown SCAN_IMAGES: $SCAN_IMAGES (on or off)" ;; esac
case $SMTP_TLS in starttls|ssl|none) ;; *) fail "unknown SMTP_TLS: $SMTP_TLS (starttls, ssl or none)" ;; esac
case $TLS_MODE in
  selfsigned) ;;
  letsencrypt)
    [ -n "$ACME_DNS_PROVIDER" ] || fail "TLS_MODE=letsencrypt needs ACME_DNS_PROVIDER, the DNS provider's name as Traefik knows it (e.g. namecheap)"
    [ -z "$ACME_DNS_ENV" ] || [ -r "$ACME_DNS_ENV" ] || fail "cannot read ACME_DNS_ENV $ACME_DNS_ENV"
    [ -z "$ACME_ROOTS" ] || [ -r "$ACME_ROOTS" ] || fail "cannot read ACME_ROOTS $ACME_ROOTS"
    [ -n "$ACME_SERVER" ] || ACME_SERVER=https://acme-v02.api.letsencrypt.org/directory
    [ -n "$ACME_EMAIL" ] || ACME_EMAIL=$ADMIN_EMAIL ;;
  *) fail "unknown TLS_MODE: $TLS_MODE" ;;
esac

# ---------- packages ----------
say "Installing Docker and ZFS"
. "$ROOT/installer/node.sh"
[ -z "$MACHINE_NAME" ] || machine_name "$MACHINE_NAME"
extra=()
command -v docker  >/dev/null || extra+=(docker.io)
# BuildKit for the docker build of the control plane's first image, whose
# Dockerfile uses its cache mounts; Ubuntu packages it apart.
docker buildx version >/dev/null 2>&1 || extra+=(docker-buildx)
command -v git     >/dev/null || extra+=(git)
command -v age-keygen >/dev/null || extra+=(age)   # the secrets' recovery key
node_packages "${extra[@]}"
systemctl enable --now docker >/dev/null

# Docker's settings: gVisor as the runtime runsc, and an optional
# pull-through mirror for Docker Hub images, e.g. to avoid its rate limit on
# anonymous pulls. Merged into daemon.json, keeping what else it says.
changed=$(python3 - "$REGISTRY_MIRROR" <<'PYTHON'
import json, os, sys
path = "/etc/docker/daemon.json"
try:
    with open(path) as f:
        cfg = json.load(f)
except FileNotFoundError:
    cfg = {}
before = json.dumps(cfg, sort_keys=True)
cfg.setdefault("runtimes", {})["runsc"] = {"path": "/usr/bin/runsc"}
if sys.argv[1]:
    cfg["registry-mirrors"] = [sys.argv[1]]
if json.dumps(cfg, sort_keys=True) != before:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        json.dump(cfg, f, indent=2)
        f.write("\n")
    print("yes")
PYTHON
)
if [ "$changed" = yes ] || ! docker info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}' | grep -qw runsc; then
  systemctl restart docker
fi
docker info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}' | grep -qw runsc || fail "Docker does not know the runtime runsc (gVisor)"

# ---------- Kubernetes ----------
# k3s, a Kubernetes in one binary, runs the platform and the apps, in its
# own containerd (installer/node.sh). Docker stays for what still needs it:
# the builds' steps and BuildKit. Other machines join as k3s agents
# (installer/join.sh).
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
k3s_node server "$DOMAIN" "$ETC/trust.crt"
say "Waiting for Kubernetes"
deadline=$((SECONDS + 300))
until kubectl get --raw /readyz >/dev/null 2>&1 && kubectl wait --for=condition=Ready node --all --timeout=10s >/dev/null 2>&1; do
  [ $SECONDS -lt $deadline ] || fail "k3s did not become ready within 5 minutes; see journalctl -u k3s"
  sleep 3
done
kubectl get namespace garrison >/dev/null 2>&1 || kubectl create namespace garrison >/dev/null
# The builds' steps and BuildKit meet on this Docker network.
# Fixed ranges, which the platform's NetworkPolicies name (garrison/platform):
# steps may reach the Git server, and nothing else of it.
docker_net() {
  local name=$1 subnet=$2; shift 2
  if docker network inspect "$name" >/dev/null 2>&1; then
    [ "$(docker network inspect "$name" --format '{{range .IPAM.Config}}{{.Subnet}}{{end}}')" = "$subnet" ] && return 0
    docker network rm "$name" >/dev/null || fail "Docker network $name is in use with another range; stop its containers and run the installer again"
  fi
  docker network create --subnet "$subnet" "$@" "$name" >/dev/null
}
docker_net garrison-builds 10.200.0.0/24
# The agents' sandboxes were Docker containers on this network before they were pods.
! docker network inspect garrison-sandboxes >/dev/null 2>&1 || docker network rm garrison-sandboxes >/dev/null 2>&1 || true

# ---------- storage ----------
say "Setting up the ZFS pool"
zfs_pool "$POOL" "$POOL_DEVICE" "$POOL_SIZE" "$POOL_ERASE"
for ds in system system/postgres system/git system/registry system/traefik; do
  zfs list "$POOL/$ds" >/dev/null 2>&1 || zfs create "$POOL/$ds"
done
# Room for the platform: Git, sign-in and deploys keep working on a full
# pool, so it can be fixed through Garrison. Set where none is; a root
# admin may change it (docs/storage.md, "Space").
for r in system/postgres:1G system/git:2G; do
  [ "$(zfs get -Hp -o value reservation "$POOL/${r%%:*}")" != 0 ] || zfs set reservation="${r#*:}" "$POOL/${r%%:*}"
done
every_headroom
sanoid_datasets "$POOL/system" "$POOL/ns"

# ---------- secrets ----------
say "Generating secrets"
mkdir -p "$ETC"
chmod 700 "$ETC"
# Kubernetes Secrets in the namespace garrison, one key each named like the
# Secret: a pod mounts the ones it needs at /run/secrets/<name>.
. "$ROOT/installer/lib.sh"
for s in postgres-password keycloak-db-password grafana-db-password garrison-db-password alerts-token sso-oidc-secret sso-public-oidc-secret grafana-oidc-secret searxng-secret-key; do
  has_secret "$s" || openssl rand -hex 32 | tr -d '\n' | put_secret "$s"
done
# The login proxies need a cookie secret of exactly 32 bytes.
for s in sso-cookie-secret sso-public-cookie-secret; do
  has_secret "$s" || openssl rand -hex 16 | tr -d '\n' | put_secret "$s"
done
# The mail server's password, which Keycloak reads; empty without one.
if [ -n "$SMTP_PASSWORD" ]; then
  printf '%s' "$SMTP_PASSWORD" | put_secret smtp-password
elif ! has_secret smtp-password || [ -z "$SMTP_HOST" ]; then
  printf '' | put_secret smtp-password
fi
# Secrets of stacks Garrison no longer has, on an installation from before:
# Open WebUI's, the chat before the app's; Gitea's, before Garrison's own
# Git server.
kubectl --namespace garrison delete secret openwebui-oidc-secret openwebui-secret-key \
  gitea-db-password gitea-oidc-secret gitea-runner-token gitea-user-runner-token --ignore-not-found >/dev/null

# The admin password is kept on disk, root-only, so a re-run can use it.
if [ ! -s "$ETC/admin-password" ]; then
  (umask 077; printf '%s' "${ADMIN_PASSWORD:-$(openssl rand -hex 16)}" > "$ETC/admin-password")
fi
has_secret admin-password || put_secret admin-password < "$ETC/admin-password"

# The setup's token: whoever has the link with it completes the
# installation in the browser (the first root admin, the LLM providers).
# It opens the setup only until that is done.
if [ ! -s "$ETC/setup-token" ]; then
  (umask 077; openssl rand -hex 24 | tr -d '\n' > "$ETC/setup-token")
fi
has_secret setup-token || put_secret setup-token < "$ETC/setup-token"
(umask 077; printf 'https://%s/setup?token=%s\n' "$DOMAIN" "$(cat "$ETC/setup-token")" > "$ETC/setup-link")

# The installation's own CA, which every part of it trusts, and the
# certificate of its domain that the CA signs. The deployer signs one more
# with it per unit, for the unit's apps at *.<unit>.<domain>: a wildcard
# covers one level only. tls.crt is the certificate followed by the CA, so
# what trusts that file trusts the CA too. An installation from before the
# CA had a self-signed tls.crt: it is made again, signed.
#
# With Let's Encrypt, tls.crt names neither <domain> nor *.<domain>: Traefik
# serves it to a client that names no host (joining, installer/join.sh)
# and asks the ACME server for no name a certificate it holds covers, its
# default one included. It is made again when the mode changes.
mkdir -p "$ETC/ca"
chmod 700 "$ETC/ca"
if [ ! -s "$ETC/ca/ca.key" ]; then
  (umask 077; openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
    -subj "/CN=Garrison CA of $DOMAIN" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -keyout "$ETC/ca/ca.key" -out "$ETC/ca/ca.crt" 2>/dev/null)
  rm -f "$ETC/tls.crt" "$ETC/tls.key"
fi
names_domain() { openssl x509 -in "$ETC/tls.crt" -noout -ext subjectAltName 2>/dev/null | grep -q "DNS:\*\.$DOMAIN"; }
if [ -s "$ETC/tls.crt" ]; then
  want=yes has=no
  [ "$TLS_MODE" != letsencrypt ] || want=no
  ! names_domain || has=yes
  [ "$want" = "$has" ] || rm -f "$ETC/tls.crt" "$ETC/tls.key"
fi
if [ ! -s "$ETC/tls.crt" ]; then
  (umask 077
    if [ "$TLS_MODE" = letsencrypt ]; then
      cn="Garrison of $DOMAIN" ext='basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\n'
    else
      cn=$DOMAIN ext="subjectAltName=DNS:$DOMAIN,DNS:*.$DOMAIN\\nbasicConstraints=CA:FALSE\\nkeyUsage=critical,digitalSignature\\nextendedKeyUsage=serverAuth\\n"
    fi
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -subj "/CN=$cn" \
      -keyout "$ETC/tls.key" -out "$ETC/ca/domain.csr" 2>/dev/null
    printf "$ext" > "$ETC/ca/domain.ext"
    openssl x509 -req -in "$ETC/ca/domain.csr" -CA "$ETC/ca/ca.crt" -CAkey "$ETC/ca/ca.key" -CAcreateserial \
      -days 825 -extfile "$ETC/ca/domain.ext" -out "$ETC/ca/domain.crt" 2>/dev/null
    cat "$ETC/ca/domain.crt" "$ETC/ca/ca.crt" > "$ETC/tls.crt")
  chmod 644 "$ETC/tls.crt"
fi
# What the installation's parts trust (trust.crt): its own certificate and
# CA, and with Let's Encrypt the roots it issues under, as Traefik then
# serves those certificates. Let's Encrypt's are in Ubuntu's store.
trust=$(cat "$ETC/tls.crt")
if [ "$TLS_MODE" = letsencrypt ]; then
  if [ -n "$ACME_ROOTS" ]; then
    roots=$(cat "$ACME_ROOTS")
  else
    roots=$(cat /usr/share/ca-certificates/mozilla/ISRG_Root_X1.crt /usr/share/ca-certificates/mozilla/ISRG_Root_X2.crt) ||
      fail "Let's Encrypt's roots (ISRG Root X1, X2) are not in /usr/share/ca-certificates/mozilla: install ca-certificates"
  fi
  trust=$(printf '%s\n%s' "$trust" "$roots")
fi
printf '%s\n' "$trust" > "$ETC/trust.crt.new" && chmod 644 "$ETC/trust.crt.new" && mv "$ETC/trust.crt.new" "$ETC/trust.crt"
# One Secret of type tls: tls.crt and tls.key, Traefik's default
# certificate, and trust.crt, which other pods mount, as tls.crt, to trust
# the installation. Made again when the files are new.
if ! has_secret tls || [ "$(kubectl --namespace garrison get secret tls --output 'jsonpath={.data.tls\.crt}' | base64 -d)" != "$(cat "$ETC/tls.crt")" ] ||
  [ "$(kubectl --namespace garrison get secret tls --output 'jsonpath={.data.trust\.crt}' | base64 -d)" != "$(cat "$ETC/trust.crt")" ]; then
  kubectl --namespace garrison create secret generic tls --type kubernetes.io/tls --from-file "tls.crt=$ETC/tls.crt" \
    --from-file "tls.key=$ETC/tls.key" --from-file "trust.crt=$ETC/trust.crt" --dry-run=client --output yaml | kubectl apply --filename - >/dev/null
fi
# The DNS provider's credentials, for Traefik: only with Let's Encrypt.
if [ "$TLS_MODE" = letsencrypt ] && [ -n "$ACME_DNS_ENV" ]; then
  kubectl --namespace garrison create secret generic acme-dns --from-env-file "$ACME_DNS_ENV" --dry-run=client --output yaml | kubectl apply --filename - >/dev/null
else
  kubectl --namespace garrison delete secret acme-dns --ignore-not-found >/dev/null
fi

# TRUST_HASH: what the installation trusts, in the pods that mount it
# (garrison.io/trust): they read it at start, and start again when it
# changes, as with another TLS_MODE.
cat > "$ETC/install.env" <<ENV
DOMAIN=$DOMAIN
TLS_MODE=$TLS_MODE
TRUST_HASH=$(sha256sum "$ETC/trust.crt" | cut -c1-12)
ACME_SERVER=$ACME_SERVER
ACME_EMAIL=$ACME_EMAIL
ACME_DNS_PROVIDER=$ACME_DNS_PROVIDER
ACME_DNS_RESOLVERS=$ACME_DNS_RESOLVERS
ACME_DNS_CHECKS=$ACME_DNS_CHECKS
SMTP_HOST=$SMTP_HOST
SMTP_PORT=$SMTP_PORT
SMTP_FROM=$SMTP_FROM
SMTP_USER=$SMTP_USER
SMTP_TLS=$SMTP_TLS
ADMIN_USER=$ADMIN_USER
ADMIN_EMAIL=$ADMIN_EMAIL
LLM_BASE_URL=$LLM_BASE_URL
LLM_MODEL=$LLM_MODEL
TIMEZONE=$TIMEZONE
SCAN_IMAGES=$SCAN_IMAGES
ENV

# The agents' LLM key, root-only. It may also be put in this file by hand:
# only the agent service reads it, on each request.
touch "$ETC/llm-api-key"
chmod 600 "$ETC/llm-api-key"
if [ -n "$LLM_API_KEY" ]; then
  printf '%s' "$LLM_API_KEY" > "$ETC/llm-api-key"
fi
# The keys of further LLM providers (llm/providers.yaml in garrison's config),
# a file each, named after the provider. The install's LLM keeps the file
# above.
mkdir -p "$ETC/llm-keys"
chmod 700 "$ETC/llm-keys"
mkdir -p "$ETC/logins"
chmod 700 "$ETC/logins"
install -m 644 "$ROOT/garrison/platform/reserved-hostnames.yaml" "$ETC/reserved-hostnames.yaml"

# The units' secrets are encrypted for their own keys, which the
# deployer makes here, and for the recovery key. Only its public half stays;
# the private half is shown once, when the install is done, to be kept
# offline: it decrypts every secret should the machine be lost.
mkdir -p "$ETC/sops"
chmod 700 "$ETC/sops"
if [ ! -s "$ETC/sops/recovery.pub" ]; then
  # A classic X25519 key, as the units' are: age 1.4 makes post-quantum
  # ones by default; age before 1.3 knows no -pq flag.
  (umask 077; age-keygen -pq=false -o "$ETC/sops/recovery-key.txt" 2>/dev/null ||
    age-keygen -o "$ETC/sops/recovery-key.txt" 2>/dev/null)
  age-keygen -y "$ETC/sops/recovery-key.txt" > "$ETC/sops/recovery.pub"
fi

registry_hosts "$ROOT"
# Earlier versions repaired Swarm's tasks at boot.
if [ -e /etc/systemd/system/garrison-repair.service ]; then
  systemctl disable garrison-repair >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/garrison-repair.service /usr/local/lib/garrison/repair-services.sh
fi
install -D -m 644 "$ETC/trust.crt" "/etc/docker/certs.d/git.$DOMAIN/ca.crt"
# With the containerd image store, Docker fetches registry tokens without
# certs.d, so a self-signed certificate must also be in the system's trust
# store, and so must an ACME server's own roots (ACME_ROOTS). Docker reads
# that store when it starts.
store=
if [ "$TLS_MODE" = selfsigned ] && ! cmp -s "$ETC/ca/ca.crt" /usr/local/share/ca-certificates/garrison.crt; then
  install -D -m 644 "$ETC/ca/ca.crt" /usr/local/share/ca-certificates/garrison.crt
  store=new
fi
if [ "$TLS_MODE" = letsencrypt ] && [ -n "$ACME_ROOTS" ] && ! cmp -s "$ACME_ROOTS" /usr/local/share/ca-certificates/garrison-acme.crt; then
  install -D -m 644 "$ACME_ROOTS" /usr/local/share/ca-certificates/garrison-acme.crt
  store=new
fi
if [ -n "$store" ]; then
  update-ca-certificates >/dev/null 2>&1
  systemctl restart docker
fi
# Inside the cluster, every name of the installation is Traefik's Service,
# as outside it is this machine: one URL for Keycloak, the Git server and the apps
# everywhere. k3s's CoreDNS reads *.override files of this ConfigMap, but
# only when it starts: its reload watches the Corefile alone, and a pod that
# started before the file reached it never rewrites. So a changed ConfigMap
# restarts it.
# A single name (git., db.) is never a name outside the cluster: it is
# what a lookup ends with once its search domains are tried, as Go and musl
# do for an address the name lacks (IPv6). CoreDNS answers that it does not
# exist instead of asking the machine's own server, which may not answer at
# all: thousands of lookups then waited five seconds each. fallthrough
# passes every other name on: without it, template answers them SERVFAIL,
# before the cluster's own names are looked up.
domain_re=$(printf '%s' "$DOMAIN" | sed 's/\./\\./g')
coredns=$(kubectl apply -f - <<YAML
apiVersion: v1
kind: ConfigMap
metadata:
  name: coredns-custom
  namespace: kube-system
data:
  garrison.override: |
    rewrite stop {
      name regex ^(.+\.)?$domain_re\.$ traefik.garrison.svc.cluster.local.
      answer auto
    }
    template ANY ANY {
      match "^[^.]+\.\$"
      rcode NXDOMAIN
      fallthrough
    }
YAML
)
if ! grep -q unchanged <<<"$coredns"; then
  # k3s deploys CoreDNS on its own, a moment after its API answers.
  for _ in $(seq 120); do
    kubectl --namespace kube-system get deployment coredns >/dev/null 2>&1 && break
    sleep 1
  done
  kubectl --namespace kube-system rollout restart deployment coredns >/dev/null
  kubectl --namespace kube-system rollout status deployment coredns --timeout 300s >/dev/null
fi

# ---------- system stack ----------
# wait_stack NAME: waits until every Deployment, StatefulSet and DaemonSet
# of the stack has rolled out: up to 30 minutes, as a first start pulls
# its images, some large, from registries that are slow some days.
wait_stack() {
  local w
  for w in $(kubectl --namespace garrison get deployments,statefulsets,daemonsets -l "garrison.io/stack=$1" -o name); do
    kubectl --namespace garrison rollout status "$w" --timeout 1800s >/dev/null || {
      kubectl --namespace garrison get pods -l "garrison.io/stack=$1" >&2 || true
      fail "stack $1 did not become ready: $w"
    }
  done
}

# The installer deploys only what is needed to build and run the deployer:
# the database, routing and login, then the Git server, the registry and
# the platform's runner (in the control plane's stack). Each stack is a repo
# of the `garrison` unit (see garrison/). Then the deployer takes over and
# deploys every repo of that unit, these included.
# platform first: its NetworkPolicies say who reaches whom from the start;
# then openebs, which the apps' volumes need.
BOOTSTRAP="platform openebs postgres traefik keycloak sso"

# The host has the CLI too: it applies these stacks as the deployer later
# does, and stays for admins (garrison applied, apply, ...).
# Interim: it is built into bin/ before installing; it will ship as a release binary.
if [ -x "$ROOT/bin/garrison" ]; then
  install -m 755 "$ROOT/bin/garrison" /usr/local/bin/garrison
fi
command -v garrison >/dev/null || fail "garrison binary missing: run 'make build' first"

# The stacks' ${VAR}s are filled in from the environment here and from
# install.env in the deployer: every setting of install.env is exported, so
# both render them alike. Else the deployer's first apply changed Traefik,
# whose restart closed port 443 under the deployer's first fetch.
set -a
. "$ETC/install.env"
set +a
export ETC
for name in $BOOTSTRAP; do
  dir=$ROOT/garrison/$name
  say "Deploying $name"
  garrison system -wait 0 "$dir" || fail "stack $name was not applied"
  wait_stack "$name"
  # With Let's Encrypt, nothing else has a certificate for the platform's
  # names: the stacks after Traefik wait for it.
  if [ "$name" = traefik ] && [ "$TLS_MODE" = letsencrypt ]; then
    say "Waiting for the certificate of $DOMAIN and *.$DOMAIN from $ACME_SERVER"
    for i in $(seq 120); do
      curl -s -o /dev/null --cacert "$ETC/trust.crt" --resolve "$DOMAIN:443:127.0.0.1" "https://$DOMAIN/" && break
      [ "$i" -lt 120 ] || fail "no certificate for $DOMAIN from $ACME_SERVER after 10 minutes: see 'kubectl -n garrison logs deploy/traefik' (the DNS provider's credentials, $ACME_DNS_ENV?)"
      sleep 5
    done
  fi
  # Optional step that needs the running service, e.g. creating accounts.
  if [ -x "$dir/configure.sh" ]; then
    "$dir/configure.sh"
    wait_stack "$name"
  fi
done

# ---------- the Git server ----------
# Its image is the control plane's, which it builds itself later: the
# first one is built here, with this machine's Docker, and handed to k3s,
# which then has it without pulling it (tag bootstrap).
say "Building the control plane's first image"
DOCKER_BUILDKIT=1 docker build -q -f "$ROOT/control-plane/Dockerfile" -t "git.$DOMAIN/garrison/control-plane:bootstrap" "$ROOT" >/dev/null ||
  fail "the control plane's image was not built"
docker save "git.$DOMAIN/garrison/control-plane:bootstrap" | k3s ctr --namespace k8s.io images import - >/dev/null ||
  fail "k3s did not take the control plane's image"
say "Deploying the Git server, the registry and the platform's runner"
garrison system -render "$ROOT/garrison/control-plane" |
  kubectl --namespace garrison apply -l garrison.io/bootstrap=true -f - >/dev/null ||
  fail "the Git server was not applied"
for d in git registry runner; do
  kubectl --namespace garrison rollout status "deployment/$d" --timeout 600s >/dev/null || {
    kubectl --namespace garrison get pods -l "app=$d" >&2 || true
    fail "$d did not become ready"
  }
done
"$ROOT/installer/git.sh" || fail "the Git server was not set up"

# ---------- BuildKit, for the user units' builds ----------
# It pushes to the registry at its public name, which it reaches on the
# host through Traefik and trusts with the installation's certificate.
{
  echo "# Written by the Garrison installer."
  echo "[registry.\"git.$DOMAIN\"]"
  echo "  ca = [\"/etc/garrison/ca.crt\"]"
  if [ -n "$REGISTRY_MIRROR" ]; then
    echo "[registry.\"docker.io\"]"
    echo "  mirrors = [\"${REGISTRY_MIRROR#https://}\"]"
  fi
  echo "[worker.oci]"
  echo "  max-parallelism = 2"
  # Its cache lives on the system disk: kept to a fifth of it, and pruned
  # while less than 15% is free (docs/storage.md, "Space").
  echo "  gc = true"
  echo "  maxUsedSpace = \"20%\""
  echo "  minFreeSpace = \"15%\""
} > "$ETC/buildkitd.toml"
install -D -m 755 "$ROOT/host/buildkit.sh" /usr/local/lib/garrison/buildkit.sh
cat > /etc/systemd/system/garrison-buildkit.service <<UNIT
[Unit]
Description=Garrison: BuildKit for the user units' pipelines
After=docker.service
Requires=docker.service

[Service]
ExecStartPre=-/usr/bin/docker rm -f garrison-buildkit
ExecStart=/usr/local/lib/garrison/buildkit.sh
ExecStop=/usr/bin/docker stop garrison-buildkit
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable garrison-buildkit >/dev/null 2>&1
systemctl restart garrison-buildkit

# ---------- control plane ----------
say "Building the control plane"
# Pushing garrison/control-plane started its build (.garrison/build.yaml),
# on the platform's runner. The build pushes the images to the registry and
# sets their tag in the repo's kubernetes.yaml; until then the tag is
# "bootstrap".
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
. "$ROOT/installer/lib.sh"
git_session "$work"
deadline=$((SECONDS + 1800))
until [ "$(git_api GET /repos/garrison/control-plane/raw/kubernetes.yaml)" = 200 ] && ! grep -q 'garrison/control-plane:bootstrap' "$work/body"; do
  if [ "$(git_api GET /repos/garrison/control-plane/builds)" = 200 ]; then
    failed=$(python3 -c 'import json,sys; b=json.load(open(sys.argv[1])); print(b[0]["id"] if b and b[0]["state"] in ("failure","error") else "")' "$work/body")
    if [ -n "$failed" ]; then
      git_api GET "/builds/$failed/log" >/dev/null
      tail -n 15 "$work/body" >&2
      fail "the control plane build failed; see its log: kubectl -n garrison logs deploy/runner"
    fi
  fi
  if [ $SECONDS -ge $deadline ]; then
    git_api GET /repos/garrison/control-plane/builds >/dev/null
    echo "latest builds: $(head -c 2000 "$work/body")" >&2
    fail "the control plane was not built within 30 minutes"
  fi
  sleep 10
done
echo "  built $(grep -oE 'garrison/control-plane:[A-Za-z0-9._-]+' "$work/body" | head -n1)"

say "Handing over to the deployer"
# The deployer deploys once here, from the host, so that failures stop the install.
# Earlier versions ran the deployer as a host service; it now runs in Swarm.
if [ -e /etc/systemd/system/garrison-controller.service ]; then
  systemctl disable --now garrison-controller >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/garrison-controller.service
  systemctl daemon-reload
fi
mkdir -p -m 700 /var/lib/garrison/deployer
garrison deploy -once
for name in $(garrison applied | awk '{ print $1 }'); do
  wait_stack "$name"
done
image=$(kubectl --namespace garrison get deployment deployer -o jsonpath='{.spec.template.spec.containers[0].image}')
case $image in "git.$DOMAIN/garrison/control-plane:"*) ;; *) fail "the deployer runs $image, not an image of the registry" ;; esac
echo "  the deployer runs $image"

say "Done"
cat <<MSG
  Keycloak  https://keycloak.$DOMAIN  (people sign in to the realm "garrison")
  Git       https://git.$DOMAIN  (git over HTTPS, with tokens from the app; the registry at /v2)
  App       https://app.$DOMAIN  (the feed, units, and chats with the agents)
  Grafana   https://grafana.$DOMAIN
  Platform  $ADMIN_USER, Garrison's own account (password in $ETC/admin-password);
            people get accounts of their own, the first one in the setup
  TLS       $( [ "$TLS_MODE" = letsencrypt ] && echo "from $ACME_SERVER, by DNS challenge ($ACME_DNS_PROVIDER); $ETC/tls.crt, without names, for joining" || echo "self-signed; certificate in $ETC/tls.crt")

  Complete the setup in your browser: the first root admin, the AI providers
  and the default model. Until then, the agents have no model to think with.

    $(cat "$ETC/setup-link")

  (also in $ETC/setup-link, readable by root only)
MSG
# Shown once: the file goes now.
if [ -s "$ETC/sops/recovery-key.txt" ]; then
  cat <<MSG

  Recovery key for every secret. Keep it offline, e.g. printed or in a
  password manager; it is not kept on this machine and is not shown again.

$(grep -v '^#' "$ETC/sops/recovery-key.txt" | sed 's/^/    /')

  With it, \`SOPS_AGE_KEY_FILE=<file holding it> sops decrypt secrets/<name>.yaml\`
  in a unit's config repo shows a secret.
MSG
  rm -f "$ETC/sops/recovery-key.txt"
fi
