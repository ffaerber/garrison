#!/usr/bin/env bash
# release.sh VERSION OUTDIR: a release of this checkout, as installations
# take it (docs/releases.md): OUTDIR/repos.tar.gz, the contents of every
# garrison/* repo in a directory of its name, assembled as the installer
# pushes them, and OUTDIR/release.json with the version and its checksum.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
version=${1:?usage: release.sh VERSION OUTDIR} out=${2:?usage: release.sh VERSION OUTDIR}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "release.sh: $version is not a version like v1.2.3" >&2; exit 2; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/repos" "$out"
for dir in "$ROOT"/garrison/*/; do
  name=$(basename "$dir")
  if [ "$name" = control-plane ]; then
    "$ROOT/installer/control-plane-tree.sh" "$work/repos/$name"
  else
    cp -r "$dir" "$work/repos/$name"
  fi
done
# The same bytes for the same tree: names sorted, no owners or times.
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -C "$work/repos" -czf "$out/repos.tar.gz" .
sum=$(sha256sum "$out/repos.tar.gz" | cut -d' ' -f1)
printf '{"version": "%s", "sha256": "%s"}\n' "$version" "$sum" > "$out/release.json"
echo "$out: $version, $(ls "$work/repos" | wc -l) repos"
