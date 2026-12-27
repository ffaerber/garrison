# Helpers for the configure.sh steps the installer runs after deploying a stack.
# They get DOMAIN, ADMIN_USER, ADMIN_EMAIL and ETC from the installer.

# in_pod WORKLOAD [VAR=VALUE...] COMMAND...: runs COMMAND in the first pod of
# WORKLOAD (e.g. deployment/keycloak) in the namespace garrison, with stdin,
# and with the variables set (kubectl exec has no -e).
in_pod() {
  local w=$1; shift
  kubectl --namespace garrison exec -i "$w" -- env "$@"
}

# has_secret NAME: whether the Secret exists in the namespace garrison.
has_secret() { kubectl --namespace garrison get secret "$1" >/dev/null 2>&1; }
# put_secret NAME: makes the Secret NAME from stdin, or replaces it, one key
# of the same name, which a pod's projected volume mounts at
# /run/secrets/NAME.
put_secret() {
  local f; f=$(mktemp); cat > "$f"
  kubectl --namespace garrison create secret generic "$1" --from-file="$1=$f" --dry-run=client --output yaml | kubectl apply --filename - >/dev/null
  rm -f "$f"
}

# wait_for SECONDS DESCRIPTION COMMAND...: retry a command until it succeeds.
wait_for() {
  local deadline=$((SECONDS + $1)) what=$2
  shift 2
  until "$@" >/dev/null 2>&1; do
    if [ $SECONDS -ge $deadline ]; then
      echo "timed out waiting for $what" >&2
      return 1
    fi
    sleep 3
  done
}

# keycloak_login: log the admin CLI inside the Keycloak container in.
# Fails while Keycloak is still starting, so it doubles as a readiness check.
keycloak_login() {
  in_pod deployment/keycloak bash -c '
    KC_CLI_PASSWORD=$(</run/secrets/admin-password) /opt/keycloak/bin/kcadm.sh config credentials \
      --config /tmp/kcadm.config --server http://localhost:8080 --realm master --user "$0"' "$ADMIN_USER"
}

# git_session DIR: writes DIR/.netrc for the platform's account, with the
# Git server's service key (garrison git-key), and defines git_api and
# git_cli, which reach the Git server at its public name through Traefik
# on this machine. The key stays in the netrc file, off every command line.
git_session() {
  GIT_WORK=$1
  local key
  key=$(garrison git-key -password-file "$ETC/admin-password")
  (umask 077; printf 'machine git.garrison.%s login %s password %s\n' "$DOMAIN" "$ADMIN_USER" "$key" > "$GIT_WORK/.netrc")
}
# git_api METHOD PATH [JSON | @FILE]: the Git server's API, /v1PATH;
# prints the HTTP status; the body goes to $GIT_WORK/body.
git_api() {
  curl -sS -o "$GIT_WORK/body" -w '%{http_code}' --netrc-file "$GIT_WORK/.netrc" --cacert "$ETC/trust.crt" \
    --resolve "git.garrison.$DOMAIN:443:127.0.0.1" -X "$1" "https://git.garrison.$DOMAIN/v1$2" \
    ${3:+-H 'Content-Type: application/json' --data-binary "$3"}
}
# git_cli ARGS: git, with the platform's account for the Git server.
git_cli() {
  HOME=$GIT_WORK GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 \
    git -c http.sslCAInfo="$ETC/trust.crt" -c "http.curloptResolve=git.garrison.$DOMAIN:443:127.0.0.1" \
        -c user.name="Garrison installer" -c user.email="$ADMIN_EMAIL" "$@"
}
