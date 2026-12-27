#!/usr/bin/env bash
# installer/git.sh: sets up Garrison's Git server once it runs (docs/git.md):
# the unit garrison with one repo per system stack, the right of its build
# account to set the control plane's tag, and the account the cluster pulls
# the platform's images with. Safe to run again: each step checks what is
# there. Runs as root on the machine, from install.sh.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
ETC=${ETC:-/etc/garrison}
[ -n "${DOMAIN:-}" ] || . "$ETC/install.env"
. "$ROOT/installer/lib.sh"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git_session "$work"
# A function, so the check runs again on every try.
git_up() { [ "$(git_api GET /health)" = 200 ]; }
wait_for 300 "the Git server" git_up

# ---------- the account the cluster pulls images with ----------
# It reads every image and changes nothing. Its token is in the Secret
# registry-pull of each namespace that runs the platform's images: the
# platform's and the sandboxes'.
pull_namespaces="garrison garrison-sandboxes"
missing=
for ns in $pull_namespaces; do
  kubectl --namespace "$ns" get secret registry-pull >/dev/null 2>&1 || missing=1
done
if [ -n "$missing" ]; then
  [ "$(git_api PUT /accounts/registry-pull '{"kind":"service","reader":true}')" = 200 ] ||
    { echo "could not make the account registry-pull: $(cat "$work/body")" >&2; exit 1; }
  # Its old tokens go: only the new one is in the Secrets.
  git_api GET /accounts/registry-pull/tokens >/dev/null
  for id in $(python3 -c 'import json,sys; print(" ".join(str(t["id"]) for t in json.load(open(sys.argv[1]))))' "$work/body"); do
    git_api DELETE "/accounts/registry-pull/tokens/$id" >/dev/null
  done
  [ "$(git_api POST /accounts/registry-pull/tokens '{"name":"cluster"}')" = 201 ] ||
    { echo "could not make the registry's pull token: $(cat "$work/body")" >&2; exit 1; }
  # Through a file, so the token is on no command line.
  (umask 077; python3 -c '
import base64, json, sys
token = json.load(open(sys.argv[1]))["secret"]
auth = base64.b64encode(("registry-pull:" + token).encode()).decode()
json.dump({"auths": {sys.argv[2]: {"auth": auth}}}, open(sys.argv[3], "w"))
' "$work/body" "git.garrison.$DOMAIN" "$work/pull.json")
  rm -f "$work/body"
  for ns in $pull_namespaces; do
    kubectl get namespace "$ns" >/dev/null 2>&1 || kubectl create namespace "$ns" >/dev/null
    kubectl --namespace "$ns" delete secret registry-pull --ignore-not-found >/dev/null
    kubectl --namespace "$ns" create secret generic registry-pull --type kubernetes.io/dockerconfigjson \
      --from-file ".dockerconfigjson=$work/pull.json" >/dev/null
  done
  rm -f "$work/pull.json"
fi

# ---------- one repo per system stack ----------
# Pushed once; after that the Git server holds the truth and the installer
# leaves the contents alone.
for dir in "$ROOT"/garrison/*/; do
  name=$(basename "$dir")
  src=$dir
  if [ "$name" = control-plane ]; then
    src=$work/control-plane-tree
    "$ROOT/installer/control-plane-tree.sh" "$src"
  fi
  # Through a variable: set -e stops at a failed push, which inside
  # printf's arguments it would not.
  result=$("$ROOT/installer/push-repo.sh" "garrison/$name" "$src")
  printf '  garrison/%s: %s\n' "$name" "$result"
done
# Repos of system stacks Garrison no longer has, on an installation from
# before: once its repo is gone, the deployer takes the stack off the
# cluster (it removes a stack whose repo is gone). Its data under
# /garrison/system stays, for an admin to delete. openwebui: the chat
# before the app's; registry and runner: in control-plane now.
for name in openwebui registry runner; do
  if [ "$(git_api GET "/repos/garrison/$name")" = 200 ]; then
    [ "$(git_api DELETE "/repos/garrison/$name")" = 204 ] || { echo "could not remove garrison/$name: $(cat "$work/body")" >&2; exit 1; }
    printf '  garrison/%s: removed, Garrison no longer has it\n' "$name"
  fi
done

# The control plane's build sets the images' tag in kubernetes.yaml on
# main (control-plane/ci/build.yaml): garrison's build account may write
# to that repo, and to no other.
[ "$(git_api PUT /repos/garrison/control-plane '{"access":{"garrison-builder":"write"}}')" = 200 ] ||
  { echo "could not let the build account set the control plane's tag: $(cat "$work/body")" >&2; exit 1; }
