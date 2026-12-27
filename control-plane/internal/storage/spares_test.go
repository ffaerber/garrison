package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

func TestSpares(t *testing.T) {
	disk := func(kv ...string) map[string]string {
		m := map[string]string{"machine": "catterick"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	url := prom(t, map[string][]map[string]string{"garrison_disk_spare_bytes": {
		disk("disk", "sdb", "id", "ata-WDC_B", "model", "WDC WD40EFPX-68C6CN0", "kind", "hdd", "holds", "1 partition: ntfs"),
		disk("disk", "sda", "id", "ata-WDC_A", "model", "WDC WD40EFPX-68C6CN0", "kind", "hdd"),
	}}, map[string]string{"garrison_disk_spare_bytes/sda": "4000787030016", "garrison_disk_spare_bytes/sdb": "4000787030016"})
	r, err := Read(context.Background(), nil, url)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Spares) != 2 || r.Spares[0].Disk != "sda" || r.Spares[0].Size != 4000787030016 {
		t.Fatalf("spares %+v", r.Spares)
	}
	if txt := r.Text(); !strings.Contains(txt, "catterick: WDC WD40EFPX-68C6CN0 (hdd, 3.6 TiB, sdb), holding 1 partition: ntfs") {
		t.Errorf("for an agent:\n%s", txt)
	}
	if got := r.ForUnits(map[string]bool{"todo": true}); got.Spares != nil {
		t.Errorf("a member sees %+v", got.Spares)
	}
}

func TestPlan(t *testing.T) {
	r := Report{Pools: []Pool{{Machine: "catterick", Name: "garrison"}, {Machine: "catterick", Name: "hdd"}, {Machine: "aldershot", Name: "ssd"}},
		Spares: []Spare{
			{Machine: "catterick", Disk: "sda", ID: "ata-WDC_A", Model: "WDC WD40EFPX-68C6CN0", Kind: "hdd"},
			{Machine: "catterick", Disk: "sdb", ID: "ata-WDC_B", Model: "WDC WD40EFPX-68C6CN0", Kind: "hdd", Holds: "1 partition: ntfs"},
			{Machine: "catterick", Disk: "nvme1n1", ID: "nvme-9100", Model: "Samsung SSD 9100 PRO 2TB", Kind: "nvme"},
			{Machine: "catterick", Disk: "sdd", Model: "no serial", Kind: "ssd"},
			{Machine: "aldershot", Disk: "sda", ID: "ata-ST", Model: "ST4000VN006-3CW104", Kind: "hdd"},
		}}
	taken := []stack.PoolSpec{{Machine: "catterick", Name: "nvme-9100pro", Disks: []string{"nvme-other"}}}

	p, err := r.Plan(PoolAsk{Machine: "catterick", Disks: []string{"nvme-9100"}}, nil)
	if err != nil || p.Name != "nvme-9100pro" || p.Class != "" || p.Erase != nil {
		t.Errorf("one disk: %+v %v", p, err)
	}
	if p, err = r.Plan(PoolAsk{Machine: "catterick", Disks: []string{"nvme-9100"}}, taken); err != nil || p.Name != "nvme-9100pro-2" {
		t.Errorf("its name taken: %+v %v", p, err)
	}
	p, err = r.Plan(PoolAsk{Machine: "catterick", Layout: "mirror", Disks: []string{"ata-WDC_A", "ata-WDC_B"}, Erase: []string{"ata-WDC_B"}}, nil)
	if err != nil || p.Name != "hdd2" || !slices.Equal(p.Erase, []string{"ata-WDC_B"}) || p.ClassOf() != "hdd" {
		t.Errorf("a mirror: %+v %v", p, err)
	}
	// Its class is the slowest disk's, said where the name does not.
	p, err = r.Plan(PoolAsk{Machine: "catterick", Layout: "mirror", Name: "bulk", Disks: []string{"nvme-9100", "ata-WDC_A"}}, nil)
	if err != nil || p.Class != "hdd" {
		t.Errorf("mixed disks: %+v %v", p, err)
	}
	for name, c := range map[string]struct {
		ask PoolAsk
		why string
	}{
		"none":               {PoolAsk{Machine: "catterick"}, "choose at least one"},
		"data, not agreed":   {PoolAsk{Machine: "catterick", Disks: []string{"ata-WDC_B"}}, "agree to erase"},
		"another machine's":  {PoolAsk{Machine: "catterick", Disks: []string{"ata-ST"}}, "no unused disk"},
		"no name of its own": {PoolAsk{Machine: "catterick", Disks: []string{""}}, "no unused disk"},
		"a pool of the name": {PoolAsk{Machine: "catterick", Name: "hdd", Disks: []string{"ata-WDC_A"}}, "a pool hdd already"},
		"asked for already":  {PoolAsk{Machine: "catterick", Disks: []string{"nvme-other"}}, "asked for already"},
	} {
		if _, err := r.Plan(c.ask, taken); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", name, err, c.why)
		}
	}
}

func TestPoolName(t *testing.T) {
	for model, want := range map[string]string{
		"Samsung SSD 9100 PRO 2TB": "nvme-9100pro", "WD_BLACK SN850X 2000GB": "nvme-sn850x", "WD Blue SN770 1TB": "nvme-sn770",
		"CT2000P5PSSD8": "nvme-ct2000p5pssd8", "": "nvme", "Micron SSD": "nvme",
	} {
		if got := poolName("nvme", []Spare{{Model: model}}); got != want {
			t.Errorf("%q: %s, want %s", model, got, want)
		}
	}
}
