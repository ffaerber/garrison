package home

import (
	"context"
	"encoding/json"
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
