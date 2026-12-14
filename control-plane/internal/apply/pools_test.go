package apply

import (
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

// A volume goes on the pool it names, or the fastest of its kind of disk,
// or the machine's fastest; the installer's pool wins a tie.
func TestChoosePool(t *testing.T) {
	pools := []string{"garrison", "hdd", "nvme-9100pro", "ssd"}
	kinds := map[string]string{"main/garrison": "file", "main/hdd": "hdd", "main/nvme-9100pro": "nvme", "main/ssd": "ssd"}
	for _, c := range []struct {
		v    stack.Volume
		want string
	}{
		{stack.Volume{Dataset: "db"}, "nvme-9100pro"},
		{stack.Volume{Dataset: "media", Class: "hdd"}, "hdd"},
		{stack.Volume{Dataset: "cache", Class: "ssd"}, "ssd"},
		{stack.Volume{Dataset: "x", Pool: "garrison"}, "garrison"},
	} {
		if got, err := choosePool("main", pools, kinds, nil, c.v); err != nil || got != c.want {
			t.Errorf("%+v: %s %v", c.v, got, err)
		}
	}
	// Kinds not known yet: the installer's pool, and no class can be met.
	if got, err := choosePool("main", pools, nil, nil, stack.Volume{Dataset: "db"}); err != nil || got != "garrison" {
		t.Errorf("no kinds: %s %v", got, err)
	}
	if _, err := choosePool("main", pools, nil, nil, stack.Volume{Dataset: "media", Class: "hdd"}); err == nil || !strings.Contains(err.Error(), "kind not known yet") {
		t.Errorf("a class without kinds: %v", err)
	}
	_, err := choosePool("main", []string{"garrison"}, map[string]string{"main/garrison": "nvme"}, nil, stack.Volume{Dataset: "media", Class: "hdd"})
	if err == nil || !strings.Contains(err.Error(), "wants a pool of hdd disks, which main does not have; its pools: garrison (nvme)") {
		t.Errorf("no hdd pool: %v", err)
	}
	if _, err := choosePool("main", pools, kinds, nil, stack.Volume{Dataset: "x", Pool: "nope"}); err == nil || !strings.Contains(err.Error(), "names the pool nope") {
		t.Errorf("an unknown pool: %v", err)
	}
	// Two of a kind: the installer's first, then by name.
	two := map[string]string{"main/garrison": "nvme", "main/a": "nvme"}
	if got, _ := choosePool("main", []string{"a", "garrison"}, two, nil, stack.Volume{Dataset: "db"}); got != "garrison" {
		t.Errorf("tie: %s", got)
	}
}

// A pool whose drive dropped out is passed over for one without trouble,
// even a slower one; chosen when nothing else fits, or when named.
func TestAPoolInTroubleIsPassedOver(t *testing.T) {
	pools := []string{"garrison", "hdd", "nvme-990pro"}
	kinds := map[string]string{"main/garrison": "ssd", "main/hdd": "hdd", "main/nvme-990pro": "nvme"}
	trouble := map[string]string{"main/nvme-990pro": "Samsung SSD 990 PRO 2TB: REMOVED"}
	for _, c := range []struct {
		v    stack.Volume
		want string
	}{
		{stack.Volume{Dataset: "db"}, "garrison"},
		{stack.Volume{Dataset: "db", Class: "nvme"}, "nvme-990pro"},
		{stack.Volume{Dataset: "db", Pool: "nvme-990pro"}, "nvme-990pro"},
		{stack.Volume{Dataset: "media", Class: "hdd"}, "hdd"},
	} {
		if got, err := choosePool("main", pools, kinds, trouble, c.v); err != nil || got != c.want {
			t.Errorf("%+v: %s %v", c.v, got, err)
		}
	}
}
