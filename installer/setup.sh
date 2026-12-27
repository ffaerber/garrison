#!/usr/bin/env bash
# installer/setup.sh --out FILE: Garrison's setup screen, as Proxmox's
# installer has one (docs/appliance.md, "The install image"). On the
# machine's console it asks what cannot be found out, then writes the
# answers file install.sh reads to FILE. install.sh runs it when given no
# --answers, on a terminal. Its screens, in order:
#
#   1. The machine's name: its host name for now (catterick, aldershot).
#   2. The domain its addresses are under (home.example: app.home.example).
#   3. The first admin's email.
#   4. The disk for the ZFS pool: each whole disk not in use, by model,
#      kind (nvme, ssd, hdd) and size, by its stable name in
#      /dev/disk/by-id; or a file on the system disk, for a machine of one
#      disk. A disk that holds anything is erased only if its name is typed.
#   5. A summary, to install or go back.
#
# whiptail draws the screens where it is (Ubuntu Server has it); otherwise
# plain questions. The time zone is the machine's; the network is the
# system's, as its own installer set it up.
set -euo pipefail

BYID=${BYID:-/dev/disk/by-id}
SYSBLOCK=${SYSBLOCK:-/sys/block}

# name_ok NAME: a machine's name: lowercase letters, digits and hyphens,
# starting with a letter, at most 63 long (as node.sh's machine_name_ok).
name_ok() { [[ $1 =~ ^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$ ]]; }

# domain_ok DOMAIN: names of letters, digits and hyphens, at least two.
domain_ok() { [[ $1 =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$ ]]; }

# email_ok EMAIL: something@a.domain.
email_ok() { [[ $1 =~ ^[^@[:space:]]+@[^@[:space:]]+\.[^@[:space:]]+$ ]]; }

# pool_disks: one line per whole disk the pool could use, by its stable
# name: "ID<tab>KIND<tab>SIZE<tab>MODEL<tab>HOLDS", HOLDS "data" if it has
# partitions, a filesystem or an old pool, else "empty". Disks in use
# (mounted, swap: the system disk) are left out, and each disk is listed
# once, by its most readable name (not wwn- or eui. ones).
pool_disks() {
  local link real base kind size model holds
  declare -A seen=()
  for link in "$BYID"/*; do
    [ -e "$link" ] || continue
    case ${link##*/} in *-part[0-9]*|wwn-*|nvme-eui.*|nvme-nvme.*|dm-*|lvm-*|md-*) continue ;; esac
    real=$(readlink -f "$link"); base=${real##*/}
    [ -e "$SYSBLOCK/$base" ] || continue
    [ -z "${seen[$base]:-}" ] || continue
    seen[$base]=1
    if lsblk -nro MOUNTPOINT "$real" 2>/dev/null | grep -q .; then continue; fi
    case $base in
      nvme*) kind=nvme ;;
      *) if [ "$(cat "$SYSBLOCK/$base/queue/rotational" 2>/dev/null)" = 1 ]; then kind=hdd; else kind=ssd; fi ;;
    esac
    size=$(( $(cat "$SYSBLOCK/$base/size" 2>/dev/null || echo 0) * 512 ))
    model=$(tr -s ' ' < "$SYSBLOCK/$base/device/model" 2>/dev/null | sed 's/ *$//' || true)
    holds=empty
    if [ -n "$(lsblk -nro NAME "$real" 2>/dev/null | sed 1d)" ] || [ -n "$(blkid -p -o value -s TYPE "$real" 2>/dev/null || true)" ]; then
      holds=data
    fi
    printf '%s\t%s\t%s\t%s\t%s\n' "${link##*/}" "$kind" "$size" "${model:-${link##*/}}" "$holds"
  done
}

# human BYTES: 2.0 TB, 512 GB.
human() { awk -v b="$1" 'BEGIN { if (b >= 1e12) printf "%.1f TB", b/1e12; else printf "%.0f GB", b/1e9 }'; }

# write_answers FILE: the answers, from NAME, DOMAIN, EMAIL, DISK (a
# stable name, or empty for a file of SIZE on the system disk) and ERASE.
write_answers() {
  local device=
  [ -z "$DISK" ] || device=$BYID/$DISK
  (umask 077; cat > "$1" <<ANSWERS
# Written by Garrison's setup screen (installer/setup.sh).
MACHINE_NAME=$NAME
DOMAIN=$DOMAIN
ADMIN_EMAIL=$EMAIL
POOL_DEVICE=$device
POOL_SIZE=$SIZE
POOL_ERASE=$ERASE
ANSWERS
  )
}

# ---------- the screens: whiptail, or plain questions ----------
TITLE="Garrison setup"
tui() { command -v whiptail >/dev/null && [ -t 0 ] && [ "${PLAIN:-}" != 1 ]; }

# ask TEXT DEFAULT: one line of text.
ask() {
  if tui; then whiptail --title "$TITLE" --inputbox "$1" 12 72 "$2" 3>&1 1>&2 2>&3
  else local a; read -r -p "$1 [$2] " a; echo "${a:-$2}"; fi
}

# choose TEXT TAG DESCRIPTION...: one of the tags.
choose() {
  local text=$1; shift
  if tui; then whiptail --title "$TITLE" --menu "$text" 20 90 10 "$@" 3>&1 1>&2 2>&3; return; fi
  local tags=() i=1 a
  echo "$text" >&2
  while [ $# -gt 0 ]; do printf '  %d) %s  %s\n' "$i" "$1" "$2" >&2; tags+=("$1"); shift 2; i=$((i + 1)); done
  read -r -p "Number: " a
  [[ $a =~ ^[0-9]+$ ]] && [ "$a" -ge 1 ] && [ "$a" -le ${#tags[@]} ] || return 1
  echo "${tags[$((a - 1))]}"
}

# agree TEXT: true if the person says yes.
agree() {
  if tui; then whiptail --title "$TITLE" --yesno "$1" 20 78; return; fi
  local a; read -r -p "$1 [y/N] " a; [[ $a =~ ^[Yy] ]]
}

say() { if tui; then whiptail --title "$TITLE" --msgbox "$1" 12 72; else echo "$1" >&2; fi; }

screens() {
  local out=$1 line choice
  NAME=$(hostname -s 2>/dev/null | tr 'A-Z' 'a-z'); DOMAIN= EMAIL= DISK= SIZE=20G ERASE=
  while :; do
    while :; do
      NAME=$(ask "1/5  The machine's name: lowercase letters, digits and hyphens (catterick, aldershot). It becomes its host name." "$NAME") || exit 1
      name_ok "$NAME" && break
      say "\"$NAME\" cannot be a machine's name: lowercase letters, digits and hyphens, starting with a letter."
    done
    while :; do
      DOMAIN=$(ask "2/5  The domain Garrison's addresses are under: with home.example, the app is at app.home.example. Your network's DNS must point them at this machine." "${DOMAIN:-$NAME.home.arpa}") || exit 1
      domain_ok "$DOMAIN" && break
      say "\"$DOMAIN\" is not a domain."
    done
    while :; do
      EMAIL=$(ask "3/5  The first admin's email: Garrison's sign-in and its alerts." "${EMAIL:-admin@$DOMAIN}") || exit 1
      email_ok "$EMAIL" && break
      say "\"$EMAIL\" is not an email address."
    done
    local menu=() disks
    disks=$(pool_disks)
    while IFS=$'\t' read -r id kind size model holds; do
      [ -n "$id" ] || continue
      line="$kind, $(human "$size"), $model"
      [ "$holds" = empty ] || line="$line, HOLDS DATA"
      menu+=("$id" "$line")
    done <<<"$disks"
    menu+=("file" "no disk of its own: a file of $SIZE on the system disk")
    choice=$(choose "4/5  The disk for Garrison's ZFS pool, which holds the apps' data. It is erased." "${menu[@]}") || exit 1
    DISK= ERASE=
    if [ "$choice" != file ]; then
      DISK=$choice
      if grep -q "^$DISK	.*	data$" <<<"$disks"; then
        line=$(ask "$DISK holds data: partitions, a filesystem or an old pool. Making the pool erases all of it. To erase it, type its name; to choose another, leave this empty." "")
        if [ "$line" != "$DISK" ]; then continue; fi
        ERASE=$DISK
      fi
    fi
    local where="a file of $SIZE on the system disk"
    [ -z "$DISK" ] || where="$DISK${ERASE:+ (erased)}"
    if agree "5/5  Install Garrison with these?

  Machine:      $NAME
  Domain:       $DOMAIN (the app at https://app.garrison.$DOMAIN)
  First admin:  $EMAIL
  ZFS pool on:  $where

No goes back to the first screen."; then
      break
    fi
  done
  write_answers "$out"
}

main() {
  local out=
  while [ $# -gt 0 ]; do
    case $1 in
      --out) out=${2:-}; shift 2 ;;
      *) echo "unknown argument: $1" >&2; exit 2 ;;
    esac
  done
  [ -n "$out" ] || { echo "usage: setup.sh --out FILE" >&2; exit 2; }
  screens "$out"
}

[ "${BASH_SOURCE[0]}" != "$0" ] || main "$@"
