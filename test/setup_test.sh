#!/usr/bin/env bash
# test/setup_test.sh: the setup screen (installer/setup.sh) on a fake
# machine: its disks in a by-id directory and a /sys/block of a temporary
# directory, lsblk and blkid as stubs. The disk list leaves out the system
# disk, lists each disk once, and says which hold data; the questions,
# answered on stdin, write the answers file, and a disk holding data is
# used only once its name is typed. test/check.sh runs it.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
failed=0
fail() { echo "FAIL  setup screen: $*"; failed=$((failed + 1)); }

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
export BYID=$dir/by-id SYSBLOCK=$dir/sys
mkdir -p "$BYID" "$SYSBLOCK" "$dir/dev" "$dir/bin"
# disk ID DEVICE KIND SECTORS MODEL: a whole disk.
disk() {
  touch "$dir/dev/$2"
  ln -s "$dir/dev/$2" "$BYID/$1"
  mkdir -p "$SYSBLOCK/$2/queue" "$SYSBLOCK/$2/device"
  if [ "$3" = hdd ]; then echo 1; else echo 0; fi > "$SYSBLOCK/$2/queue/rotational"
  echo "$4" > "$SYSBLOCK/$2/size"
  echo "$5" > "$SYSBLOCK/$2/device/model"
}
disk nvme-Samsung_SSD_990_PRO_2TB_S6Z nvme0n1 nvme 3907029168 "Samsung SSD 990 PRO 2TB"
ln -s "$dir/dev/nvme0n1" "$BYID/nvme-eui.0025385b31b0b0b0"      # the same disk again
disk nvme-WD_Blue_SN580_1TB_ABC nvme1n1 nvme 1953525168 "WD Blue SN580 1TB"   # the system disk
ln -s "$dir/dev/nvme1n1p1" "$BYID/nvme-WD_Blue_SN580_1TB_ABC-part1"
disk ata-WDC_WD40EFPX_WX1 sda hdd 7814037168 "WDC WD40EFPX-68C"
# The system disk is mounted; sda holds a filesystem.
cat > "$dir/bin/lsblk" <<STUB
#!/bin/sh
case "\$*" in *MOUNTPOINT*nvme1n1*) echo / ;; *MOUNTPOINT*) ;; *NAME*) echo x ;; esac
STUB
cat > "$dir/bin/blkid" <<STUB
#!/bin/sh
case "\$*" in *sda*) echo ext4 ;; esac
STUB
chmod +x "$dir/bin/lsblk" "$dir/bin/blkid"
export PATH=$dir/bin:$PATH

# shellcheck source=../installer/setup.sh
. installer/setup.sh
list=$(pool_disks)
[ "$(wc -l <<<"$list")" = 2 ] || fail "two disks to choose from, not: $list"
grep -q $'^nvme-Samsung_SSD_990_PRO_2TB_S6Z\tnvme\t2000398934016\tSamsung SSD 990 PRO 2TB\tempty$' <<<"$list" || fail "the 990 PRO, empty: $list"
grep -q $'^ata-WDC_WD40EFPX_WX1\thdd\t.*\tdata$' <<<"$list" || fail "the hard disk, holding data: $list"
grep -q "SN580" <<<"$list" && fail "the system disk is offered: $list"
name_ok catterick && ! name_ok Catterick && ! name_ok 2fast || fail "machine names"
domain_ok home.example && ! domain_ok home && ! domain_ok 'a b.example' || fail "domains"

# The questions on stdin: name, domain, email, the disk by number, yes.
out=$dir/answers.env
# The disks are listed by name: 1 the hard disk, 2 the 990 PRO, 3 a file.
PLAIN=1 bash installer/setup.sh --out "$out" <<<$'catterick\nhome.example\n\n2\ny\n' >/dev/null 2>&1 || fail "the screens did not end"
grep -qx 'MACHINE_NAME=catterick' "$out" && grep -qx 'DOMAIN=home.example' "$out" && grep -qx 'ADMIN_EMAIL=admin@home.example' "$out" &&
  grep -qx "POOL_DEVICE=$BYID/nvme-Samsung_SSD_990_PRO_2TB_S6Z" "$out" && grep -qx 'POOL_ERASE=' "$out" || fail "answers: $(cat "$out" 2>/dev/null)"
# The disk holding data: not typed, back to the start; typed, erased.
rm -f "$out"
PLAIN=1 bash installer/setup.sh --out "$out" <<<$'catterick\nhome.example\n\n1\n\ncatterick\nhome.example\n\n1\nata-WDC_WD40EFPX_WX1\ny\n' >/dev/null 2>&1 || fail "the screens with a disk holding data did not end"
grep -qx "POOL_ERASE=ata-WDC_WD40EFPX_WX1" "$out" || fail "the hard disk, erased by name: $(cat "$out" 2>/dev/null)"
# No disk: a file on the system disk.
PLAIN=1 bash installer/setup.sh --out "$out" <<<$'catterick\nhome.example\nme@home.example\n3\ny\n' >/dev/null 2>&1
grep -qx 'POOL_DEVICE=' "$out" && grep -qx 'ADMIN_EMAIL=me@home.example' "$out" || fail "a file on the system disk: $(cat "$out" 2>/dev/null)"
# A name that cannot be a machine's is asked again.
PLAIN=1 bash installer/setup.sh --out "$out" <<<$'Catterick!\ncatterick\nhome.example\n\n3\ny\n' >/dev/null 2>&1
grep -qx 'MACHINE_NAME=catterick' "$out" || fail "a bad name asked again: $(cat "$out" 2>/dev/null)"

exit $((failed > 0))
