package stack

import (
	"strings"
	"testing"
)

func TestAddPool(t *testing.T) {
	p := PoolSpec{Machine: "catterick", Name: "hdd", Disks: []string{"ata-WDC_A"}}
	for name, raw := range map[string]string{
		"no file": "", "only comments": "# our pools\n", "an empty list": "pools: []\n", "nothing in it": "# our pools\npools:\n",
		"one there": "# our pools\npools:\n  - machine: catterick # the big one\n    name: nvme-9100pro\n    disks: [nvme-A]\n",
	} {
		out, err := AddPool([]byte(raw), p)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		ps, err := ParsePools(out)
		if err != nil || ps.Pools[len(ps.Pools)-1].Name != "hdd" || len(ps.Pools) != 1+strings.Count(raw, "name:") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if strings.Contains(raw, "our pools") && !strings.Contains(string(out), "# our pools") || strings.Contains(raw, "the big one") && !strings.Contains(string(out), "# the big one") {
			t.Errorf("%s: a comment is gone:\n%s", name, out)
		}
	}
	if _, err := AddPool([]byte("pools: 3\n"), p); err == nil {
		t.Error("a file that does not parse was changed")
	}
	if _, err := AddPool([]byte("pools:\n  - {machine: catterick, name: ssd, disks: [ata-WDC_A]}\n"), p); err == nil {
		t.Error("a disk in two pools")
	}
}
