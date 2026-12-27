package gitops

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/storage"
)

type heard struct{ list []events.Event }

func (h *heard) Record(_ context.Context, e events.Event) { h.list = append(h.list, e) }

// An unused disk is told once, also over a restart of the deployer.
func TestTellSpares(t *testing.T) {
	h, dir := &heard{}, t.TempDir()
	disk := storage.Spare{Machine: "catterick", Disk: "sdb", ID: "ata-WDC_B", Model: "WDC WD40EFPX", Kind: "hdd", Size: 4000787030016, Holds: "1 partition: ntfs"}
	for range 3 {
		c := &Config{Org: "garrison", WorkDir: dir, Events: h}
		c.tellSpares(context.Background(), []storage.Spare{disk, {Machine: "catterick", Disk: "sdc", Kind: "ssd"}})
		c.tellSpares(context.Background(), nil)
	}
	if len(h.list) != 1 {
		t.Fatalf("told %d times: %+v", len(h.list), h.list)
	}
	e := h.list[0]
	if e.Title != "catterick has an unused disk: WDC WD40EFPX (hdd, 3.6 TiB, sdb), holding 1 partition: ntfs" || e.Audience != events.AudienceMembers || e.Unit != "garrison" || !strings.Contains(e.Detail, "erases") {
		t.Errorf("told %+v", e)
	}
}
