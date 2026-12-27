package home

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"garrison/control-plane/internal/storage"
)

// Where data is: every pool for everyone, the volumes of their own units,
// every unit's for a root admin.
func TestStorage(t *testing.T) {
	s := traceServer()
	s.Storage = func(context.Context) (storage.Report, error) {
		return storage.Report{
			Pools: []storage.Pool{{Machine: "main", Name: "nvme-9100pro", Class: "nvme", Disks: []storage.Disk{{Disk: "nvme0n1", Model: "Samsung SSD 9100 PRO 2TB", Kind: "nvme", Link: "PCIe 5 x4"}}}},
			Volumes: []storage.Volume{
				{Unit: "todo", Kind: "app", App: "todo.todo", Name: "db", Machine: "main", Pool: "nvme-9100pro"},
				{Unit: "lab", Kind: "app", App: "x.lab", Name: "data", Machine: "main", Pool: "nvme-9100pro"},
			},
		}, nil
	}
	h := s.APIHandler("https://app.garrison.home.test")
	for who, want := range map[string]int{"alice": 2, "dave": 1, "erin": 0} {
		w := apiGet(h, who, "/v1/storage")
		var got struct {
			Pools   []storage.Pool   `json:"pools"`
			Volumes []storage.Volume `json:"volumes"`
			All     bool             `json:"all"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %v %s", who, w.Code, err, w.Body.String())
		}
		if len(got.Pools) != 1 || got.Pools[0].Disks[0].Link != "PCIe 5 x4" || len(got.Volumes) != want || got.All != (who == "alice") {
			t.Errorf("%s sees %+v", who, got)
		}
		if who == "dave" && got.Volumes[0].Unit != "todo" {
			t.Errorf("dave sees %+v", got.Volumes)
		}
	}
}

// A pool is asked for by root admins only, of what the machines report.
func TestNewPool(t *testing.T) {
	s := traceServer()
	s.Storage = func(context.Context) (storage.Report, error) {
		return storage.Report{Spares: []storage.Spare{{Machine: "catterick", Disk: "sda", ID: "ata-WDC_A", Kind: "hdd"}}}, nil
	}
	var got storage.PoolAsk
	s.NewPool = func(_ context.Context, person string, rep storage.Report, ask storage.PoolAsk) (int, error) {
		if got = ask; person != "alice" || len(rep.Spares) != 1 {
			t.Errorf("%s asks, of %+v", person, rep)
		}
		if ask.Machine == "" {
			return 0, storage.ErrRefused
		}
		return 9, nil
	}
	h := s.APIHandler("https://app.garrison.home.test")
	for who, want := range map[string]bool{"alice": true, "dave": false} {
		if seen := strings.Contains(apiGet(h, who, "/v1/storage").Body.String(), "ata-WDC_A"); seen != want {
			t.Errorf("%s sees the unused disk: %v", who, seen)
		}
	}
	if w := apiSend(h, "POST", "dave", "/v1/storage/pools", `{"machine":"catterick","disks":["ata-WDC_A"]}`); w.Code != http.StatusForbidden || got.Machine != "" {
		t.Errorf("dave: %d", w.Code)
	}
	if w := apiSend(h, "POST", "alice", "/v1/storage/pools", `{"machine":"catterick","disks":["ata-WDC_A"]}`); w.Code != 200 || !strings.Contains(w.Body.String(), "9") || got.Disks[0] != "ata-WDC_A" {
		t.Errorf("alice: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "POST", "alice", "/v1/storage/pools", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("refused: %d", w.Code)
	}
}
