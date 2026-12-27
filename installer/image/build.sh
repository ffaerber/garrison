#!/usr/bin/env bash
# installer/image/build.sh [OPTIONS]: Garrison's install image, to write to a
# USB stick or boot in a VM: Talos Linux with a page of Garrison's on it
# (docs/talos.md, "The install image"). Booted, the machine's screen shows an
# address and a code. On that page, from any browser on the network, a person
# chooses the disks and the names; the machine installs itself, and the page
# gives its keys and leads on to Garrison's own setup.
#
#   --defaults FILE  answers of install.sh's (test/answers) the page does not
#                    ask for, e.g. REGISTRY_MIRROR
#   --code CODE      the code, instead of one the machine makes at each start:
#                    for the tests only, as whoever has the image knows it
#   --out FILE       the image (bin/garrison.iso)
#
# Runs on this computer with Docker. The machine needs the internet while it
# installs: the platform's images are fetched then.
#
# Two extensions of Talos's are made: garrison-setup, the page with its tools
# and this checkout, which goes on the machine's disk too, as the setup goes
# on there after the restart; and garrison-installer, on the image alone,
# which holds Talos's installer with the first. The first update of Talos
# (docs/talos.md) puts the Image Factory's own Talos in place of both.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$ROOT"
KUBERNETES_VERSION=v1.38.0   # kubectl's
IMAGER=ghcr.io/siderolabs/imager
CRANE=gcr.io/go-containerregistry/crane:latest

defaults= code= out=bin/garrison.iso
while [ $# -gt 0 ]; do
  case $1 in
    --defaults) defaults=$2; shift 2 ;;
    --code) code=$2; shift 2 ;;
    --out) out=$2; shift 2 ;;
    *) sed -n '2,/^set -e/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 2 ;;
  esac
done
[ -z "$defaults" ] || [ -r "$defaults" ] || { echo "--defaults $defaults: no such file" >&2; exit 2; }
say() { printf '==> [%dm%02ds] %s\n' $((SECONDS / 60)) $((SECONDS % 60)) "$*"; }

version=$(sed -n 's/^TALOS_VERSION=${TALOS_VERSION:-\(v[0-9.]*\)}$/\1/p' installer/talos/install.sh)
schematic=$(installer/talos/install.sh schematic)
[[ $version == v* && $schematic =~ ^[0-9a-f]{64}$ ]] || { echo "no Talos version or schematic: $version $schematic" >&2; exit 1; }

mkdir -p bin/image
work=$(mktemp -d "$ROOT/bin/image/work.XXXXXX")
port=5057 registry=garrison-image-registry-$$
[ -n "${KEEP_WORK:-}" ] || trap 'docker rm -f "$registry" >/dev/null 2>&1; rm -rf "$work" 2>/dev/null || docker run --rm -v "$ROOT/bin/image:/w" alpine:3.25 rm -rf "/w/${work##*/}"' EXIT
docker run -d --rm --name "$registry" -p "127.0.0.1:$port:5000" registry:3 >/dev/null
here=127.0.0.1:$port

say "Building garrison and the page"
make --no-print-directory build >/dev/null

# extension NAME VERSION DESCRIPTION: its manifest.
manifest() {
  printf 'version: v1alpha1\nmetadata:\n  name: %s\n  version: "%s"\n  author: Garrison\n  description: %s\n  compatibility:\n    talos:\n      version: ">= v1.15.0"\n' "$1" "$2" "$3"
}

say "The page's extension: its tools and this checkout"
mkdir -p "$work/tools/garrison/image" "$work/setup/rootfs/usr/local/etc/containers" "$work/setup/rootfs/usr/local/lib/containers"
cp bin/garrison-setup "$work/tools/garrison-setup"
# What install.sh takes along (installer/talos/install.sh): tracked and new
# files, never ignored ones such as .env.
{ git ls-files -co --exclude-standard -- install.sh installer garrison control-plane schemas templates files sandbox ui go.mod go.sum host |
    while read -r f; do [ -e "$f" ] && echo "$f"; done; echo bin/garrison; } | tar -cf - -T - | tar -C "$work/tools/garrison" -xf -
printf '%s' "$version" > "$work/tools/garrison/image/version"
printf '%s' "$schematic" > "$work/tools/garrison/image/schematic"
[ -z "$code" ] || printf '%s' "$code" > "$work/tools/garrison/image/code"
[ -z "$defaults" ] || grep -vE '^(#|$|(DOMAIN|ADMIN_EMAIL|TIMEZONE|POOL_DEVICE)=)' "$defaults" > "$work/tools/garrison/image/defaults.env"
docker build -q -t garrison-setup-tools --build-arg TALOS_VERSION="$version" --build-arg KUBERNETES_VERSION="$KUBERNETES_VERSION" \
  -f installer/image/Dockerfile "$work/tools" >/dev/null
manifest garrison-setup "$(git describe --always --dirty)" "Garrison's setup page" > "$work/setup/manifest.yaml"
cp installer/image/garrison-image.yaml installer/image/garrison-disk.yaml "$work/setup/rootfs/usr/local/etc/containers/"
# Where garrison-image finds the installer on the image; on the disk it is
# empty, but there, as Talos mounts it.
mkdir -p "$work/setup/rootfs/usr/local/lib/garrison-installer"
# Each service has its folder; the same files twice take their place once.
printf 'FROM garrison-setup-tools AS tools\nFROM scratch\nCOPY setup/ /\nCOPY --from=tools / /rootfs/usr/local/lib/containers/garrison-image/\nCOPY --from=tools / /rootfs/usr/local/lib/containers/garrison-disk/\n' > "$work/setup.Dockerfile"
docker build -q -t "$here/garrison-setup:1" -f "$work/setup.Dockerfile" "$work" >/dev/null && docker push -q "$here/garrison-setup:1" >/dev/null

# The Image Factory names its images' content in an extension without files,
# by which Talos's updates find the same image (docs/talos.md).
mkdir -p "$work/schematic/rootfs"
manifest schematic "$schematic" "Image Factory's schematic" > "$work/schematic/manifest.yaml"
printf 'FROM scratch\nCOPY schematic/ /\n' > "$work/schematic.Dockerfile"
docker build -q -t "$here/schematic:1" -f "$work/schematic.Dockerfile" "$work" >/dev/null && docker push -q "$here/schematic:1" >/dev/null

# The extensions of installer/talos/install.sh's schematic, in Talos's release.
docker run --rm "$CRANE" export "ghcr.io/siderolabs/extensions:$version" - | tar -xOf - image-digests > "$work/digests"
args=(--extra-kernel-arg panic=10)
for e in $(sed -n "/^SCHEMATIC='/,/'\$/s#^ *- siderolabs/\([a-z-]*\).*#\1#p" installer/talos/install.sh); do
  ref=$(grep -E "/$e:" "$work/digests") || { echo "Talos $version has no extension $e" >&2; exit 1; }
  args+=(--system-extension-image "$ref")
done
args+=(--system-extension-image "$here/schematic:1" --system-extension-image "$here/garrison-setup:1")
imager() { docker run --rm --network host -v "$work/out:/out" "$IMAGER:$version" "$@" "${args[@]}" > "$work/imager.log" 2>&1 || { tail -20 "$work/imager.log" >&2; return 1; }; }

say "Talos's installer, with the page"
mkdir -p "$work/out" "$work/installer/rootfs/usr/local/lib"
imager installer --platform=metal
docker run --rm --network host -u "$(id -u):$(id -g)" -v "$work:/w" "$CRANE" push /w/out/installer-amd64.tar "$here/installer:$version" >/dev/null
docker run --rm --network host -u "$(id -u):$(id -g)" -v "$work:/w" "$CRANE" pull --format=oci --platform linux/amd64 "$here/installer:$version" /w/installer/rootfs/usr/local/lib/garrison-installer
manifest garrison-installer "$version" "Talos's installer, for the machine this image starts" > "$work/installer/manifest.yaml"
printf 'FROM scratch\nCOPY installer/ /\n' > "$work/installer.Dockerfile"
docker build -q -t "$here/garrison-installer:1" -f "$work/installer.Dockerfile" "$work" >/dev/null && docker push -q "$here/garrison-installer:1" >/dev/null

say "The image"
args+=(--system-extension-image "$here/garrison-installer:1")
imager iso
mkdir -p "$(dirname "$out")"
docker run --rm -v "$work/out:/w" alpine:3.25 chown "$(id -u):$(id -g)" /w/metal-amd64.iso
mv "$work/out/metal-amd64.iso" "$out"
say "Done: $out ($(du -h "$out" | cut -f1)). Write it to a USB stick, e.g. sudo dd if=$out of=/dev/sdX bs=4M status=progress conv=fsync"
