package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/storage"
)

func TestProposePool(t *testing.T) {
	env, g := newGit(t)
	env.Person("root", true)
	env.Person("alice", false)
	env.Repo("garrison", "config", map[string]string{"README.md": "config\n"})
	ctx := context.Background()
	rep := storage.Report{Spares: []storage.Spare{
		{Machine: "catterick", Disk: "sda", ID: "ata-WDC_A", Model: "WDC WD40EFPX", Kind: "hdd", Size: 4 << 40},
		{Machine: "catterick", Disk: "sdb", ID: "ata-WDC_B", Model: "WDC WD40EFPX", Kind: "hdd", Size: 4 << 40, Holds: "1 partition: ntfs"},
	}}
	ask := storage.PoolAsk{Machine: "catterick", Layout: "mirror", Disks: []string{"ata-WDC_A", "ata-WDC_B"}}
	if _, err := g.ProposePool(ctx, "alice", rep, ask); !errors.Is(err, ErrForbidden) {
		t.Errorf("alice, no root admin: %v", err)
	}
	if _, err := g.ProposePool(ctx, "root", rep, ask); !errors.Is(err, storage.ErrRefused) {
		t.Errorf("not agreed to erase: %v", err)
	}
	ask.Erase = []string{"ata-WDC_B"}
	n, err := g.ProposePool(ctx, "root", rep, ask)
	if err != nil {
		t.Fatal(err)
	}
	got := changeFiles(t, env, "garrison", "config", int64(n))["storage/pools.yaml"]
	for _, want := range []string{"machine: catterick", "name: hdd", "layout: mirror", "ata-WDC_A", "erase:\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if ch := env.Get("garrison", "config", int64(n)); ch.Author != "root" || !strings.Contains(ch.Body, "erased for good:** ata-WDC_B") {
		t.Errorf("the change: %+v", ch)
	}
	// One disk of a mirror alone is no mirror.
	ask.Disks = ask.Disks[:1]
	if _, err := g.ProposePool(ctx, "root", rep, ask); !errors.Is(err, storage.ErrRefused) {
		t.Errorf("a mirror of one: %v", err)
	}
}
