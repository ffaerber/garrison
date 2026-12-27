#!/usr/bin/env bash
# push-repo.sh [--update] UNIT/NAME SOURCE_DIR
#
# Creates the repo in the Git server if it is missing (the unit too) and
# fills its main branch with
# SOURCE_DIR. An existing repo is left alone unless --update is given; then
# main is made to match SOURCE_DIR in a new commit. Image tags that the repo's
# own build has set (UNIT/NAME:<tag> in kubernetes.yaml) are kept. In the
# unit garrison, the branch upstream gets what main then holds, Garrison as
# installed, which releases are merged from (docs/releases.md); a repo
# without it gets it from main.
#
# Runs as root on the machine. Prints created, updated <commit> or unchanged.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
. "$ROOT/installer/lib.sh"
ETC=${ETC:-/etc/garrison}
[ -n "${DOMAIN:-}" ] || . "$ETC/install.env"

update=
[ "${1:-}" = --update ] && { update=1; shift; }
[ $# = 2 ] || { echo "usage: push-repo.sh [--update] UNIT/NAME SOURCE_DIR" >&2; exit 2; }
full=$1 src=$2 org=${1%/*} name=${1#*/}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git_session "$work"
remote=https://git.garrison.$DOMAIN/$full.git

# upstream_from_main: the branch upstream at main's tip, where it is missing.
upstream_from_main() {
  [ "$org" = garrison ] || return 0
  [ "$(git_api GET "/repos/$full/branches")" = 200 ] || { echo "could not list $full's branches: $(cat "$work/body")" >&2; exit 1; }
  grep -q '"name":"upstream"' "$work/body" && return 0
  [ "$(git_api POST "/repos/$full/branches" '{"name":"upstream","from":"main"}')" = 201 ] ||
    { echo "could not make $full's branch upstream: $(cat "$work/body")" >&2; exit 1; }
}

created=
case $(git_api GET "/repos/$full") in
  200) [ -n "$update" ] || { upstream_from_main; echo unchanged; exit 0; } ;;
  404)
    if [ "$(git_api GET "/units/$org")" = 404 ]; then
      status=$(git_api PUT "/units/$org" '{}')
      case $status in 200|201) ;; *) echo "could not create the unit $org: $status $(cat "$work/body")" >&2; exit 1 ;; esac
    fi
    status=$(git_api PUT "/repos/$full" '{"private":false}')
    case $status in 200|201) ;; *) echo "could not create $full: $status $(cat "$work/body")" >&2; exit 1 ;; esac
    created=1 ;;
  *) echo "could not look up $full: $(cat "$work/body")" >&2; exit 1 ;;
esac

if [ -n "$created" ]; then
  mkdir "$work/repo"
  git_cli -C "$work/repo" init -q -b main
else
  git_cli clone -q --branch main "$remote" "$work/repo" 2>/dev/null || {
    mkdir -p "$work/repo"; git_cli -C "$work/repo" init -q -b main; }
fi

# Remember tags this repo's build set, replace the contents, put the tags back.
tag=
# Most repos have no image of their own: grep then finds nothing, which is no error.
if [ -f "$work/repo/kubernetes.yaml" ]; then
  tag=$(grep -oE "/$full:[A-Za-z0-9._-]+" "$work/repo/kubernetes.yaml" | head -n1 | sed 's/.*://' || true)
fi
find "$work/repo" -mindepth 1 -maxdepth 1 ! -name .git -exec rm -rf {} +
cp -r "$src"/. "$work/repo/"
if [ -n "$tag" ] && [ "$tag" != bootstrap ]; then
  sed -i -E "s#(/$full:)[A-Za-z0-9._-]+#\1$tag#g" "$work/repo/kubernetes.yaml"
fi

git_cli -C "$work/repo" add -A
if git_cli -C "$work/repo" rev-parse -q --verify HEAD >/dev/null && git_cli -C "$work/repo" diff --cached --quiet; then
  upstream_from_main
  echo unchanged
  exit 0
fi
git_cli -C "$work/repo" commit -q -m "$([ -n "$created" ] && echo "Initial contents from the installer" || echo "Update from $(hostname)")"
git_cli -C "$work/repo" push -q "$remote" main
[ "$org" != garrison ] || git_cli -C "$work/repo" push -q --force "$remote" HEAD:upstream
[ -n "$created" ] && echo created || echo "updated $(git_cli -C "$work/repo" rev-parse --short=12 HEAD)"
