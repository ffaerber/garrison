# shellcheck shell=bash
# ---------- sections ----------
# system: the stacks the installer deploys are up and safe.
section_system() {
echo "# system stack"
check "ZFS pool is online"                 test "$(zpool list -H -o health garrison)" = ONLINE
# A test VM's pool is on its drive, a virtual NVMe (test/vm/nvme.sh), as
# on a real machine, not on a file.
if [ -b /dev/loop40 ]; then
  check "the pool is on the machine's drive" bash -c 'zpool list -v -H -P garrison | grep -q "/dev/loop40"'
fi
check "Keycloak serves OIDC discovery over valid TLS" status_is 200 keycloak /realms/master/.well-known/openid-configuration 300
public_issuer() { req keycloak "https://keycloak.$DOMAIN/realms/master/.well-known/openid-configuration" | grep -q "\"issuer\":\"https://keycloak.$DOMAIN/realms/master\""; }
check "Keycloak issuer uses the public hostname" public_issuer
check "the Git server is healthy over valid TLS" status_is 200 git /v1/health
check "its API answers the platform's key"  test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/units/garrison")" = 200
check "and refuses a wrong one"            test "$(req git -o /dev/null -w '%{http_code}' -H "Authorization: Bearer wrong" "https://git.$DOMAIN/v1/units")" = 401
check "and the admin password itself"      test "$(req git -o /dev/null -w '%{http_code}' -u "$ADMIN_USER:$(cat $ETC/admin-password)" "https://git.$DOMAIN/v1/units")" = 401
redirect=$(curl -sS --max-time 10 -o /dev/null -w '%{http_code} %{redirect_url}' --resolve "git.$DOMAIN:80:127.0.0.1" "http://git.$DOMAIN/")
check "HTTP redirects to HTTPS"            grep -q "^30[18] https://git.$DOMAIN/" <<<"$redirect"
check "Postgres is not published on the host" bash -c '! (ss -ltn | grep -q ":5432 ")'

echo "# who reaches whom (garrison/platform's NetworkPolicies)"
# reaches FROM HOST PORT: whether a connection from FROM opens. FROM is
# "pod" (a pod of another namespace, as an app's would be), "job" (a
# Docker container on the pipelines' network) or "garrison" (a pod of the
# platform without a role, like the agents' browser).
reaches() {
  local from=$1 host=$2 port=$3
  case $from in
    job) docker run --rm --network garrison-builds --dns 10.43.0.10 busybox:1.38 nc -z -w 3 "$host" "$port" >/dev/null 2>&1 ;;
    pod|garrison)
      local ns=garrison-check; [ "$from" = garrison ] && ns=garrison
      kubectl get namespace "$ns" >/dev/null 2>&1 || kubectl create namespace "$ns" >/dev/null
      kubectl --namespace "$ns" run "probe-$RANDOM" --rm -i --quiet --restart=Never --image=busybox:1.38 \
        --overrides='{"spec":{"automountServiceAccountToken":false}}' -- nc -z -w 3 "$host" "$port" >/dev/null 2>&1 ;;
  esac
}
pg=postgres.garrison.svc.cluster.local gitsrv=git.garrison.svc.cluster.local
check "a pod of another namespace cannot reach Postgres"   bash -c "$(declare -f reaches); ! reaches pod $pg 5432"
check "nor the Git server's port"                          bash -c "$(declare -f reaches); ! reaches pod $gitsrv 3000"
check "a build's step reaches the Git server"              bash -c "$(declare -f reaches); reaches job $gitsrv 3000"
check "but not Postgres"                                   bash -c "$(declare -f reaches); ! reaches job $pg 5432"
check "nor the user runner's Docker guard"                 bash -c "$(declare -f reaches); ! reaches job guard.garrison.svc.cluster.local 2375"
check "a pod of the platform without a role cannot reach Postgres" bash -c "$(declare -f reaches); ! reaches garrison $pg 5432"
check "everyone reaches the installation's names, through Traefik" bash -c "$(declare -f reaches); reaches pod git.$DOMAIN 443"
# The cluster's DNS answers a single name (git.) itself, that it does not
# exist, instead of asking the machine's server, which may never answer
# (install.sh, coredns-custom); every other name still resolves.
# nslookup exits 1 on NXDOMAIN, which pipefail would take for the check's
# failure: its output is read first.
single() { local out; out=$(kubectl --namespace garrison exec deployment/deployer -- nslookup -timeout=2 -type=aaaa git. 2>&1); grep -q NXDOMAIN <<<"$out"; }
# CoreDNS takes up coredns-custom when the ConfigMap reaches its pod and it
# reloads, a minute or two after the install wrote it.
check "a single name is answered at once, that it does not exist" until_true 180 single
cluster_name() { kubectl --namespace garrison exec deployment/deployer -- nslookup -timeout=2 sso.garrison.svc.cluster.local 2>&1 | grep -q '^Address: 10\.'; }
check "and the cluster's own names still resolve" cluster_name
kubectl delete namespace garrison-check --wait=false >/dev/null 2>&1 || true

}
