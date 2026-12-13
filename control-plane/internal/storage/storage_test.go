package storage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// prom answers each query with the series given for its metric's name.
func prom(t *testing.T, series map[string][]map[string]string, values map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		name, _, _ := strings.Cut(q, "{")
		var result []any
		for _, l := range series[name] {
			v := values[name+"/"+l["dataset"]+l["pool"]]
			if v == "" {
				v = "1"
			}
			result = append(result, map[string]any{"metric": l, "value": []any{1.0, v}})
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"result": result}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestWhereIsWhat(t *testing.T) {
	fast := map[string]string{"machine": "main", "pool": "nvme-9100pro"}
	slow := map[string]string{"machine": "main", "pool": "hdd"}
	with := func(m map[string]string, kv ...string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			out[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	app := map[string]string{"machine": "main", "dataset": "nvme-9100pro/ns/todo/stacks/desk/desk.todo.db", "unit": "todo", "kind": "app"}
	share := map[string]string{"machine": "main", "dataset": "hdd/ns/todo/shares/todo.shares.photos", "unit": "todo", "kind": "share"}
	other := map[string]string{"machine": "main", "dataset": "hdd/ns/lab/stacks/x/x.lab.data", "unit": "lab", "kind": "app"}
	parent := map[string]string{"machine": "main", "dataset": "hdd/ns/lab/stacks/x", "unit": "lab", "kind": "app"}
	url := prom(t, map[string][]map[string]string{
		"garrison_zfs_pool_size_bytes":      {fast, slow},
		"garrison_zfs_pool_allocated_bytes": {fast, slow},
		"garrison_zfs_pool_healthy":         {with(fast, "health", "ONLINE"), with(slow, "health", "DEGRADED")},
		"garrison_zfs_pool_class":           {with(fast, "class", "nvme"), with(slow, "class", "hdd")},
		"garrison_zfs_pool_disk_info": {
			with(fast, "disk", "nvme0n1", "id", "nvme-Samsung_SSD_9100_PRO_2TB_S7Y", "model", "Samsung SSD 9100 PRO 2TB", "kind", "nvme", "link", "PCIe 5 x4"),
			with(slow, "disk", "sda", "model", "WDC WD40EFPX", "kind", "hdd"),
			with(slow, "disk", "sdb", "model", "WDC WD40EFPX", "kind", "hdd"),
		},
		"garrison_zfs_dataset_used_bytes":  {app, share, other, parent},
		"garrison_zfs_dataset_quota_bytes": {app},
	}, map[string]string{
		"garrison_zfs_pool_size_bytes/nvme-9100pro":                                      "2000000000000",
		"garrison_zfs_dataset_used_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db":  "1610612736",
		"garrison_zfs_dataset_quota_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db": "2147483648",
	})
	r, err := Read(context.Background(), nil, url)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Pools) != 2 || r.Pools[0].Name != "hdd" || r.Pools[0].Health != "DEGRADED" {
		t.Fatalf("pools %+v", r.Pools)
	}
	if got := r.Pools[0].Drives(); got != "WDC WD40EFPX (hdd) ×2" {
		t.Errorf("hdd drives: %s", got)
	}
	if got := r.Pools[1].Drives(); got != "Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)" {
		t.Errorf("nvme drives: %s", got)
	}
	if len(r.Volumes) != 3 {
		t.Fatalf("volumes %+v", r.Volumes)
	}
	db := r.Volumes[2]
	if db.App != "desk.todo" || db.Name != "db" || db.Pool != "nvme-9100pro" || db.Used != 1610612736 || db.Quota != 2147483648 {
		t.Errorf("db %+v", db)
	}
	if sh := r.Volumes[1]; sh.Kind != "share" || sh.Name != "photos" || sh.Pool != "hdd" {
		t.Errorf("share %+v", sh)
	}
	mine := r.ForUnits(map[string]bool{"todo": true})
	if len(mine.Volumes) != 2 || len(mine.Pools) != 2 {
		t.Errorf("todo's: %+v", mine)
	}
	if none := r.ForUnits(nil); len(none.Volumes) != 0 || len(none.Pools) != 2 {
		t.Errorf("no units: %+v", none)
	}
	text := mine.Text()
	for _, want := range []string{"main/nvme-9100pro: nvme, Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)", "todo, desk.todo, db: main/nvme-9100pro, 1.5 GiB of 2.0 GiB", "todo, share, photos: main/hdd"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "lab") {
		t.Errorf("lab's volume shown to todo:\n%s", text)
	}
}
