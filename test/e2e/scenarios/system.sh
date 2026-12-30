# shellcheck shell=bash
# ---------- sections ----------
# system: the stacks the installer deploys are up and safe.
section_system() {
echo "# system stack"
check "ZFS pool is online"                 test "$(zpool list -H -o health garrison)" = ONLINE
# A test VM has one disk: the pool is on what Talos leaves of it.
check "the pool is on the machine's drive" bash -c 'zpool list -v -H -P garrison | grep -q "/dev/"'
check "Keycloak serves OIDC discovery over valid TLS" status_is 200 keycloak.garrison /realms/master/.well-known/openid-configuration 300
public_issuer() { req keycloak.garrison "https://keycloak.garrison.$DOMAIN/realms/master/.well-known/openid-configuration" | grep -q "\"issuer\":\"https://keycloak.garrison.$DOMAIN/realms/master\""; }
check "Keycloak issuer uses the public hostname" public_issuer
check "the Git server is healthy over valid TLS" status_is 200 git.garrison /v1/health
check "its API answers the platform's key"  test "$(git_api "" -o /dev/null -w '%{http_code}' "$api/units/garrison")" = 200
check "and refuses a wrong one"            test "$(req git.garrison -o /dev/null -w '%{http_code}' -H "Authorization: Bearer wrong" "https://git.garrison.$DOMAIN/v1/units")" = 401
check "and the admin password itself"      test "$(req git.garrison -o /dev/null -w '%{http_code}' -u "$ADMIN_USER:$(cat $ETC/admin-password)" "https://git.garrison.$DOMAIN/v1/units")" = 401
redirect=$(curl -sS --max-time 10 -o /dev/null -w '%{http_code} %{redirect_url}' --resolve "git.garrison.$DOMAIN:80:127.0.0.1" "http://git.garrison.$DOMAIN/")
check "HTTP redirects to HTTPS"            grep -q "^30[18] https://git.garrison.$DOMAIN/" <<<"$redirect"
check "Postgres is not published on the host" bash -c '! (ss -ltn | grep -q ":5432 ")'

echo "# who reaches whom (garrison/platform's NetworkPolicies)"
# reaches FROM HOST PORT: whether a connection from FROM opens. FROM is
# "pod" (a pod of another namespace, as an app's would be), "job" (a pod
# where the builds run) or "garrison" (a pod of the
# platform without a role, like the agents' browser).
# A job waits as the builds do (render.WaitForRules): the rules on what a
# pod reaches hold two seconds after it starts.
reaches() {
  local from=$1 host=$2 port=$3
  case $from in
    job)
      kubectl --namespace garrison-builds run "probe-$RANDOM" --rm -i --quiet --restart=Never --image=busybox:1.38 --labels=garrison.build=probe \
        --overrides='{"spec":{"automountServiceAccountToken":false}}' -- sh -c 'sleep 4; nc -z -w 3 "$0" "$1"' "$host" "$port" >/dev/null 2>&1 ;;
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
check "it reaches BuildKit, by the name in the build files" bash -c "$(declare -f reaches); reaches job garrison-buildkit 1234"
check "which no other pod does"                            bash -c "$(declare -f reaches); ! reaches pod garrison-buildkit.garrison.svc.cluster.local 1234"
# A build runs an app's code too: the internet, not the home nor the machine.
# The deployer sets these rules (gitops/network.go), soon after the install.
machine=$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')
build_shut() { ! reaches job "$machine" 6443; }
check "a build does not reach the machine's Kubernetes" until_true 180 build_shut
home_shut() { ! reaches job "${machine%.*}.1" 53; }
check "nor a device of the home"                           until_true 30 home_shut
check "it reaches the internet"                            until_true 30 reaches job example.com 443
buildkit_opens() { kubectl --namespace garrison exec deployment/garrison-buildkit -- nc -z -w 4 "$1" "$2" >/dev/null 2>&1; }
buildkit_shut() { ! buildkit_opens "${machine%.*}.1" 53 && ! buildkit_opens "$machine" 6443; }
check "nor do a Dockerfile's steps, in BuildKit"          until_true 30 buildkit_shut
check "which reach the internet"                           until_true 30 buildkit_opens example.com 443
check "a pod of the platform without a role cannot reach Postgres" bash -c "$(declare -f reaches); ! reaches garrison $pg 5432"
check "everyone reaches the installation's names, through Traefik" bash -c "$(declare -f reaches); reaches pod git.garrison.$DOMAIN 443"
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

echo "# what a build may be (garrison/platform, the admission policy garrison-builds)"
# build_pod OVERRIDES: whether Kubernetes would take such a pod there.
build_pod() {
  kubectl --namespace garrison-builds run probe --image=busybox:1.38 --restart=Never --labels=garrison.build=probe --dry-run=server --overrides="$1" >/dev/null 2>&1
}
check "a plain one is taken"               build_pod '{"spec":{"automountServiceAccountToken":false}}'
refused() { ! build_pod "$1"; }
check "not one with a token of the API"    refused '{"spec":{"automountServiceAccountToken":true}}'
check "nor on the machine's network"       refused '{"spec":{"automountServiceAccountToken":false,"hostNetwork":true}}'
check "nor with the machine's folders"     refused '{"spec":{"automountServiceAccountToken":false,"volumes":[{"name":"h","hostPath":{"path":"/"}}]}}'
check "nor privileged"                     refused '{"spec":{"automountServiceAccountToken":false,"containers":[{"name":"probe","image":"busybox:1.38","securityContext":{"privileged":true}}]}}'
# The tests' machine has a Docker of its own, for the tests; nothing of
# Garrison's uses it.
no_docker() { ! grep -q 'docker\.sock' <<<"$(kubectl get pods --all-namespaces --output json)" && [ -z "$(docker ps -q 2>/dev/null)" ]; }
check "nothing of Garrison's runs in Docker" no_docker

}
