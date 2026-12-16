#!/usr/bin/env bash
# installer/iso/build.sh [OPTIONS]: Garrison's install image, an ISO to
# write to a USB stick (or boot in a VM): Ubuntu 26.04's server installer,
# which installs by itself (autoinstall), with Garrison on it. Booted:
#
#   1. Ubuntu's installer asks for the disk to install on (every disk on it
#      is erased) and for the login's name and password, and installs.
#   2. The machine starts again from that disk; on its console, Garrison's
#      setup screen asks what it needs (installer/setup.sh) and its
#      installer runs (garrison-firstboot.service, firstboot.sh).
#   3. The console, and every login prompt, gives the link to finish the
#      setup in a browser.
#
# It needs the internet while it installs: Ubuntu's packages and the
# platform's images are fetched then.
#
#   --answers FILE   install.sh's answers (test/answers): the setup screen
#                    asks nothing then
#   --disk largest   install on the largest disk without asking (for a test
#                    VM: never on a machine whose disks hold anything)
#   --login NAME:HASH  the login, with its password's hash (openssl passwd
#                    -6), instead of asking
#   --ssh-key FILE   a public key that may log in by SSH
#   --test           for the test VMs (scenario iso): Incus's agent in the
#                    installed system, from Incus's config drive, so `incus
#                    exec` reaches it, and sudo without a password
#   --out FILE       the image (bin/garrison.iso)
#
# Runs on this computer with Docker; the image is Ubuntu's, downloaded once
# to bin/iso/ and checked against its SHA-256, with this checkout (its
# tracked and new files, and bin/garrison, built) added.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$ROOT"

# Ubuntu's image: 26.04.1, released in August 2026.
UBUNTU_ISO=ubuntu-26.04.1-live-server-amd64.iso
UBUNTU_URL=https://releases.ubuntu.com/26.04/$UBUNTU_ISO
UBUNTU_SHA256=cc8a95cde20f6ced61a322420de00f10cc3c90ced545daa46cb9c1a117f1d927
TOOLS_IMAGE=ubuntu:26.04

answers= disk= login= ssh_key= agent= out=bin/garrison.iso
while [ $# -gt 0 ]; do
  case $1 in
    --answers) answers=$2; shift 2 ;;
    --disk) disk=$2; shift 2 ;;
    --login) login=$2; shift 2 ;;
    --ssh-key) ssh_key=$2; shift 2 ;;
    --test) agent=1; shift ;;
    --out) out=$2; shift 2 ;;
    *) sed -n '2,/^set -e/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 2 ;;
  esac
done
[ -z "$disk" ] || [ "$disk" = largest ] || { echo "--disk: only 'largest'" >&2; exit 2; }
[ -z "$answers" ] || [ -s "$answers" ] || { echo "--answers $answers: no such file" >&2; exit 2; }
[ -z "$ssh_key" ] || [ -s "$ssh_key" ] || { echo "--ssh-key $ssh_key: no such file" >&2; exit 2; }
[ -z "$login" ] || [[ $login == ?*:\$6\$* ]] || { echo "--login NAME:HASH, the hash from openssl passwd -6" >&2; exit 2; }

say() { printf '==> %s\n' "$*"; }

# Ubuntu's image, once.
mkdir -p bin/iso
if ! echo "$UBUNTU_SHA256  bin/iso/$UBUNTU_ISO" | sha256sum --check --status 2>/dev/null; then
  say "Downloading $UBUNTU_ISO"
  curl -fL --retry 3 -o "bin/iso/$UBUNTU_ISO.part" "$UBUNTU_URL"
  echo "$UBUNTU_SHA256  bin/iso/$UBUNTU_ISO.part" | sha256sum --check --status ||
    { echo "$UBUNTU_ISO: not the SHA-256 it should have" >&2; rm -f "bin/iso/$UBUNTU_ISO.part"; exit 1; }
  mv "bin/iso/$UBUNTU_ISO.part" "bin/iso/$UBUNTU_ISO"
fi

work=$(mktemp -d "$ROOT/bin/iso/work.XXXXXX")
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/nocloud" "$work/garrison"

say "Packing this checkout and bin/garrison"
make --no-print-directory build >/dev/null
{ git ls-files -co --exclude-standard | while read -r f; do [ -e "$f" ] && echo "$f"; done; echo bin/garrison; } |
  tar -czf "$work/garrison/garrison.tar.gz" -T -
[ -z "$answers" ] || install -m 600 "$answers" "$work/garrison/answers.env"

# The autoinstall: what Ubuntu's installer does without asking. It asks
# for the disk and the login, unless given.
{
  echo "#cloud-config"
  echo "autoinstall:"
  echo "  version: 1"
  interactive=()
  [ -n "$disk" ] || interactive+=(storage)
  [ -n "$login" ] || interactive+=(identity)
  echo "  interactive-sections: [$(IFS=,; echo "${interactive[*]}")]"
  echo "  refresh-installer: {update: false}"
  echo "  locale: en_US.UTF-8"
  echo "  keyboard: {layout: us}"
  # The whole disk, without LVM: Garrison's pool is a disk of its own or a
  # file on this one (installer/setup.sh).
  if [ -n "$disk" ]; then
    echo "  storage: {layout: {name: direct, match: {size: largest}}}"
  else
    echo "  storage: {layout: {name: direct}}"
  fi
  if [ -n "$login" ]; then
    echo "  identity: {hostname: garrison, username: \"${login%%:*}\", password: \"${login#*:}\", realname: Garrison}"
  fi
  echo "  ssh:"
  echo "    install-server: true"
  if [ -n "$ssh_key" ]; then
    echo "    allow-pw: false"
    echo "    authorized-keys: [\"$(head -n1 "$ssh_key")\"]"
  fi
  echo "  late-commands:"
  echo "    - mkdir -p /target/opt/garrison && tar -xzf /cdrom/garrison/garrison.tar.gz -C /target/opt/garrison"
  echo "    - install -m 644 /target/opt/garrison/installer/iso/garrison-firstboot.service /target/etc/systemd/system/"
  echo "    - curtin in-target -- systemctl enable garrison-firstboot.service"
  echo "    - if [ -f /cdrom/garrison/answers.env ]; then install -D -m 600 /cdrom/garrison/answers.env /target/etc/garrison/answers.env; fi"
  if [ -n "$agent" ]; then
    # Incus's config drive holds its agent and the script that sets it up.
    echo "    - mkdir -p /run/incus-config && (mount -t virtiofs config /run/incus-config || mount -t 9p config /run/incus-config) && cp -r /run/incus-config /target/tmp/incus-config && curtin in-target -- sh -c 'cd /tmp/incus-config && ./install.sh' && rm -rf /target/tmp/incus-config"
  fi
  if [ -n "$agent" ]; then
    echo "    - echo '${login%%:*} ALL=(ALL) NOPASSWD:ALL' > /target/etc/sudoers.d/90-garrison-test && chmod 440 /target/etc/sudoers.d/90-garrison-test"
  fi
  echo "  shutdown: reboot"
} > "$work/nocloud/user-data"
touch "$work/nocloud/meta-data"

say "Writing $out"
# The boot menu: Garrison's entry first, chosen after 5 seconds.
docker run --rm -v "$ROOT:/src" -w /src -e WORK="${work#"$ROOT/"}" -e IN="bin/iso/$UBUNTU_ISO" -e OUT="$out" \
  -e OWNER="$(id -u):$(id -g)" "$TOOLS_IMAGE" bash -euc '
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq >/dev/null && apt-get install -y -qq xorriso >/dev/null
  xorriso -osirrox on -indev "$IN" -extract /boot/grub/grub.cfg "$WORK/grub.cfg" >/dev/null 2>&1
  chmod u+w "$WORK/grub.cfg"
  {
    echo "set default=0"
    echo "set timeout=5"
    echo "menuentry \"Install Garrison (erases the disk you choose)\" {"
    echo "  set gfxpayload=keep"
    echo "  linux /casper/vmlinuz autoinstall ds=nocloud\\;s=/cdrom/nocloud/ ---"
    echo "  initrd /casper/initrd"
    echo "}"
    grep -v "^set default\|^set timeout" "$WORK/grub.cfg"
  } > "$WORK/grub.new"
  rm -f "$OUT"
  xorriso -indev "$IN" -outdev "$OUT" \
    -map "$WORK/nocloud" /nocloud -map "$WORK/garrison" /garrison -map "$WORK/grub.new" /boot/grub/grub.cfg \
    -boot_image any replay >/dev/null 2>&1
  chown -R "$OWNER" "$OUT" "$WORK"'
say "Done: $out ($(du -h "$out" | cut -f1)). Write it to a USB stick, e.g. sudo dd if=$out of=/dev/sdX bs=4M status=progress conv=fsync"
