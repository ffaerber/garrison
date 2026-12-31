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
			v := values[name+"/"+l["dataset"]+l["pool"]+l["disk"]+l["type"]]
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
	headroom := map[string]string{"machine": "main", "dataset": "nvme-9100pro/reserved", "unit": "", "kind": "other"}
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
		"garrison_zfs_dataset_used_bytes":      {app, share, other, parent},
		"garrison_zfs_dataset_quota_bytes":     {app},
		"garrison_zfs_dataset_live_bytes":      {app},
		"garrison_zfs_dataset_snapshots_bytes": {app},
		"garrison_zfs_dataset_reserved_bytes":  {headroom},
	}, map[string]string{
		"garrison_zfs_dataset_live_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db":      "1073741824",
		"garrison_zfs_dataset_snapshots_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db": "536870912",
		"garrison_zfs_dataset_reserved_bytes/nvme-9100pro/reserved":                          "200000000000",
		"garrison_zfs_pool_size_bytes/nvme-9100pro":                                          "2000000000000",
		"garrison_zfs_dataset_used_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db":      "1610612736",
		"garrison_zfs_dataset_quota_bytes/nvme-9100pro/ns/todo/stacks/desk/desk.todo.db":     "2147483648",
	})
	r, err := Read(context.Background(), nil, url)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Pools) != 2 || r.Pools[0].Name != "hdd" || r.Pools[0].Health != "DEGRADED" || r.Pools[1].Reserved != 200000000000 {
		t.Fatalf("pools %+v", r.Pools)
	}
	if r.Pools[0].Risk != "" || !strings.Contains(r.Pools[1].Risk, "copies to another machine take only the pool garrison") {
		t.Errorf("risks: hdd %q, nvme %q", r.Pools[0].Risk, r.Pools[1].Risk)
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
	if db.App != "desk.todo" || db.Name != "db" || db.Pool != "nvme-9100pro" || db.Used != 1610612736 || db.Live != 1073741824 || db.Snaps != 536870912 || db.Quota != 2147483648 {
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
	for _, want := range []string{"main/nvme-9100pro: nvme, Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)", "todo, desk.todo, db: main/nvme-9100pro, 1.0 GiB of 2.0 GiB, snapshots 512.0 MiB", "kept free for headroom and the platform", "todo, share, photos: main/hdd"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "lab") {
		t.Errorf("lab's volume shown to todo:\n%s", text)
	}
}

// After a restart the reporter's pod has a new address, and Prometheus still
// answers with what the old one said: nothing is there twice, nor counted so.
// The Storage page stopped at the second row of the same volume.
func TestARestartCountsNothingTwice(t *testing.T) {
	both := func(kv ...string) []map[string]string {
		var out []map[string]string
		for _, at := range []string{"10.0.0.1:9100", "10.0.0.2:9100"} {
			m := map[string]string{"machine": "main", "instance": at, "job": "node"}
			for i := 0; i < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			out = append(out, m)
		}
		return out
	}
	spare := both("disk", "sdb", "id", "ata-B", "holds", "")
	spare[1]["holds"] = "ext4"
	r, err := Read(context.Background(), nil, prom(t, map[string][]map[string]string{
		"garrison_zfs_pool_size_bytes":        both("pool", "garrison"),
		"garrison_zfs_pool_disk_info":         both("pool", "garrison", "disk", "sda"),
		"garrison_zfs_pool_disk_errors":       both("pool", "garrison", "disk", "sda", "type", "read"),
		"garrison_zfs_dataset_used_bytes":     both("dataset", "garrison/ns/todo/stacks/web/web.todo.db", "unit", "todo", "kind", "app"),
		"garrison_zfs_dataset_reserved_bytes": both("dataset", "garrison/reserved", "kind", "other"),
		"garrison_disk_spare_bytes":           spare,
	}, map[string]string{"garrison_zfs_dataset_reserved_bytes/garrison/reserved": "100"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Volumes) != 1 || len(r.Pools) != 1 || len(r.Spares) != 1 {
		t.Fatalf("report %+v", r)
	}
	if p := r.Pools[0]; len(p.Disks) != 1 || p.Disks[0].Errors != 1 || p.Reserved != 100 {
		t.Errorf("pool %+v", p)
	}
}

// A drive that drops off its bus, as a Samsung 990 PRO did in production: SMART
// stays perfect, the kernel's errors tell it first, then ZFS loses it.
func TestADriveThatDropsOut(t *testing.T) {
	pool := map[string]string{"machine": "catterick", "pool": "chain"}
	with := func(kv ...string) map[string]string {
		out := map[string]string{"machine": "catterick", "pool": "chain"}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	read := func(disk, state, kernel, read string) Pool {
		t.Helper()
		url := prom(t, map[string][]map[string]string{
			"garrison_zfs_pool_size_bytes":     {pool},
			"garrison_zfs_pool_healthy":        {with("health", "ONLINE")},
			"garrison_zfs_pool_disk_info":      {with("disk", disk, "model", "Samsung SSD 990 PRO 4TB", "kind", "nvme")},
			"garrison_zfs_pool_disk_online":    {with("disk", disk, "state", state)},
			"garrison_zfs_pool_disk_errors":    {with("disk", disk, "type", "read"), with("disk", disk, "type", "write"), with("disk", disk, "type", "checksum")},
			"garrison_disk_kernel_errors":      {{"machine": "catterick", "disk": disk}},
			"garrison_disk_smart_healthy":      {{"machine": "catterick", "disk": disk}},
			"garrison_disk_smart_wear_percent": {{"machine": "catterick", "disk": disk}},
			"garrison_disk_smart_media_errors": {{"machine": "catterick", "disk": disk}},
		}, map[string]string{
			"garrison_zfs_pool_disk_errors/chain" + disk + "read":     read,
			"garrison_zfs_pool_disk_errors/chain" + disk + "write":    "0",
			"garrison_zfs_pool_disk_errors/chain" + disk + "checksum": "0",
			"garrison_disk_kernel_errors/" + disk:                     kernel,
			"garrison_disk_smart_wear_percent/" + disk:                "6",
			"garrison_disk_smart_media_errors/" + disk:                "0",
		})
		r, err := Read(context.Background(), nil, url)
		if err != nil || len(r.Pools) != 1 || len(r.Pools[0].Disks) != 1 {
			t.Fatalf("%+v %v", r, err)
		}
		return r.Pools[0]
	}

	p := read("nvme0n1", "ONLINE", "5", "0")
	d := p.Disks[0]
	if d.State != "ONLINE" || d.KernelErrors != 5 || d.Errors != 0 || d.SMART == nil || !d.SMART.Healthy || d.SMART.Wear != 6 || d.SMART.Spare != -1 {
		t.Fatalf("before: %+v %+v", d, d.SMART)
	}
	trouble := strings.Join(d.Trouble(), "; ")
	if !strings.Contains(trouble, "5 kernel errors") || !strings.Contains(trouble, "nvme_core.default_ps_max_latency_us=0") || strings.Contains(trouble, "SMART") {
		t.Errorf("before: %s", trouble)
	}
	if text := (Report{Pools: []Pool{p}}).Text(); !strings.Contains(text, "trouble with Samsung SSD 990 PRO 4TB (nvme0n1): 5 kernel errors") {
		t.Errorf("text:\n%s", text)
	}

	d = read("nvme-Samsung_SSD_990_PRO_4TB_S7DNNJ0X", "REMOVED", "0", "3").Disks[0]
	trouble = strings.Join(d.Trouble(), "; ")
	if !strings.HasPrefix(trouble, "REMOVED: the machine lost this drive") || !strings.Contains(trouble, "3 read, write or checksum errors") {
		t.Errorf("after: %s", trouble)
	}

	if got := (Disk{State: "ONLINE", SMART: &SMART{Healthy: true, Wear: 6, Spare: 100, Temperature: 49}}).Trouble(); len(got) != 0 {
		t.Errorf("a healthy drive: %v", got)
	}
}

// The installer's pool of one disk is at risk until another machine keeps
// a copy of it; a pool of two disks is not; a pool in trouble says why.
func TestPoolRisk(t *testing.T) {
	one := Pool{Name: "garrison", Disks: []Disk{{Disk: "nvme0n1"}}}
	if r := one.risk(false); !strings.Contains(r, "storage/copies.yaml") {
		t.Errorf("no copy: %q", r)
	}
	if r := one.risk(true); r != "" {
		t.Errorf("copied: %q", r)
	}
	if r := (Pool{Name: "hdd", Disks: []Disk{{Disk: "sda"}, {Disk: "sdb"}}}).risk(false); r != "" {
		t.Errorf("two disks: %q", r)
	}
	lost := Pool{Name: "chain", Health: "DEGRADED", Disks: []Disk{{Disk: "nvme1n1", Model: "Samsung SSD 990 PRO 2TB", State: "REMOVED"}}}
	if tr := strings.Join(lost.Trouble(), "; "); !strings.Contains(tr, "the pool is DEGRADED") || !strings.Contains(tr, "Samsung SSD 990 PRO 2TB: REMOVED") {
		t.Errorf("trouble: %s", tr)
	}
}
