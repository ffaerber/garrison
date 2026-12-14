package stack

import (
	"strings"
	"testing"
)

func TestParsePools(t *testing.T) {
	good := `pools:
  - machine: main
    name: nvme-9100pro
    disks: [nvme-Samsung_SSD_9100_PRO_2TB_S7YANJ0X123456]
  - machine: main
    name: hdd
    layout: raidz1
    disks: [ata-WDC_WD40EFPX-68C6CN0_WD-WX12D3456789, ata-WDC_WD40EFPX-68C6CN0_WD-WX12D3456790, ata-ST4000VN006-3CW104_ZW60ABCD]
    erase: [ata-ST4000VN006-3CW104_ZW60ABCD]
    label: the big array in the basement
  - machine: node2
    name: bulk
    class: hdd
    layout: mirror
    disks: [/var/lib/garrison/disks/a.img, /var/lib/garrison/disks/b.img]
`
	ps, err := ParsePools([]byte(good))
	if err != nil || len(ps.Pools) != 3 {
		t.Fatalf("%v %+v", err, ps)
	}
	if c := ps.Pools[0].ClassOf(); c != "nvme" {
		t.Errorf("class of nvme-9100pro: %q", c)
	}
	if c := ps.Pools[2].ClassOf(); c != "hdd" {
		t.Errorf("class given: %q", c)
	}
	if ps, err := ParsePools(nil); err != nil || len(ps.Pools) != 0 {
		t.Errorf("an empty file: %v", err)
	}
	for name, c := range map[string]struct{ yaml, why string }{
		"the installer's":  {"pools: [{machine: main, name: garrison, disks: [nvme-a]}]", "installer's pool"},
		"no class":         {"pools: [{machine: main, name: fast, disks: [nvme-a]}]", "a class"},
		"a bad class":      {"pools: [{machine: main, name: fast, class: tape, disks: [nvme-a]}]", "class: one of"},
		"two disks, none":  {"pools: [{machine: main, name: hdd, disks: [ata-a, ata-b]}]", "takes one disk"},
		"a short mirror":   {"pools: [{machine: main, name: hdd, layout: mirror, disks: [ata-a]}]", "at least 2 disks"},
		"a bad layout":     {"pools: [{machine: main, name: hdd, layout: raid5, disks: [ata-a]}]", "layout: none"},
		"a device path":    {"pools: [{machine: main, name: hdd, disks: [/dev/sda]}]", "not a name in /dev/disk/by-id"},
		"a disk twice":     {"pools: [{machine: main, name: hdd, disks: [ata-a]}, {machine: main, name: hdd2, disks: [ata-a]}]", "is in hdd already"},
		"a pool twice":     {"pools: [{machine: main, name: hdd, disks: [ata-a]}, {machine: main, name: hdd, disks: [ata-b]}]", "two pools called hdd"},
		"erase another":    {"pools: [{machine: main, name: hdd, disks: [ata-a], erase: [ata-b]}]", "not one of its disks"},
		"a bad machine":    {"pools: [{machine: Main, name: hdd, disks: [ata-a]}]", "not a machine's name"},
		"an unknown field": {"pools: [{machine: main, name: hdd, disks: [ata-a], size: 4T}]", "not a list of pools"},
	} {
		if _, err := ParsePools([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", name, err, c.why)
		}
	}
}
