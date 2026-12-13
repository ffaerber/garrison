// Package storage tells where data is: each machine's pools with the
// drives under them, and every app volume and share with its pool
// (docs/storage.md, "Where is what"). It reads what the zfs DaemonSet's
// metrics script (garrison/openebs/zfs-metrics.sh) gives Prometheus every
// minute.
package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Disk is one disk of a pool.
type Disk struct {
	Disk  string `json:"disk"`  // its device, nvme0n1, or a file's path
	ID    string `json:"id"`    // its stable name in /dev/disk/by-id, with make, model and serial
	Model string `json:"model"` // as the disk says it
	Kind  string `json:"kind"`  // nvme, ssd, hdd or file
	Link  string `json:"link"`  // an NVMe's PCIe link as it runs: PCIe 5 x4
}

// Pool is a ZFS pool of a machine.
type Pool struct {
	Machine   string `json:"machine"`
	Name      string `json:"name"`
	Class     string `json:"class"` // the kind of its slowest disk
	Health    string `json:"health"`
	Size      int64  `json:"size"`
	Allocated int64  `json:"allocated"`
	Disks     []Disk `json:"disks"`
}

// Volume is an app environment's volume or a unit's share, and where it is.
type Volume struct {
	Unit    string `json:"unit"`
	Kind    string `json:"kind"` // app or share
	App     string `json:"app"`  // the environment's stack, <label>.<unit>; empty for a share
	Name    string `json:"name"` // the volume's or share's name
	Machine string `json:"machine"`
	Pool    string `json:"pool"`
	Dataset string `json:"dataset"`
	Used    int64  `json:"used"`
	Quota   int64  `json:"quota"` // 0: none
}

// Report is where everything is.
type Report struct {
	Pools   []Pool   `json:"pools"`
	Volumes []Volume `json:"volumes"`
}

// sample is one series of an instant query.
type sample struct {
	Labels map[string]string
	Value  float64
}

// query runs an instant PromQL query.
func query(ctx context.Context, client *http.Client, prometheus, q string) ([]sample, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, prometheus+"/api/v1/query?"+url.Values{"query": {q}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prometheus: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  []any             `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s %s", resp.Status, out.Error)
	}
	var s []sample
	for _, r := range out.Data.Result {
		v := 0.0
		if len(r.Value) == 2 {
			if str, ok := r.Value[1].(string); ok {
				v, _ = strconv.ParseFloat(str, 64)
			}
		}
		s = append(s, sample{r.Metric, v})
	}
	return s, nil
}

// Read asks Prometheus where everything is.
func Read(ctx context.Context, client *http.Client, prometheus string) (Report, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	var err error
	get := func(q string) []sample {
		if err != nil {
			return nil
		}
		var s []sample
		s, err = query(ctx, client, prometheus, q)
		return s
	}
	var r Report
	pools := map[string]*Pool{} // by machine/pool
	pool := func(l map[string]string) *Pool {
		k := l["machine"] + "/" + l["pool"]
		if pools[k] == nil {
			pools[k] = &Pool{Machine: l["machine"], Name: l["pool"]}
		}
		return pools[k]
	}
	for _, s := range get("garrison_zfs_pool_size_bytes") {
		pool(s.Labels).Size = int64(s.Value)
	}
	for _, s := range get("garrison_zfs_pool_allocated_bytes") {
		pool(s.Labels).Allocated = int64(s.Value)
	}
	for _, s := range get("garrison_zfs_pool_healthy") {
		pool(s.Labels).Health = s.Labels["health"]
	}
	for _, s := range get("garrison_zfs_pool_class") {
		pool(s.Labels).Class = s.Labels["class"]
	}
	for _, s := range get("garrison_zfs_pool_disk_info") {
		l := s.Labels
		p := pool(l)
		p.Disks = append(p.Disks, Disk{Disk: l["disk"], ID: l["id"], Model: l["model"], Kind: l["kind"], Link: l["link"]})
	}
	quota := map[string]int64{}
	for _, s := range get(`garrison_zfs_dataset_quota_bytes{kind=~"app|share"}`) {
		quota[s.Labels["machine"]+"/"+s.Labels["dataset"]] = int64(s.Value)
	}
	for _, s := range get(`garrison_zfs_dataset_used_bytes{kind=~"app|share"}`) {
		if v, ok := volume(s.Labels); ok {
			v.Used = int64(s.Value)
			v.Quota = quota[v.Machine+"/"+v.Dataset]
			r.Volumes = append(r.Volumes, v)
		}
	}
	if err != nil {
		return Report{}, err
	}
	for _, p := range pools {
		slices.SortFunc(p.Disks, func(a, b Disk) int { return strings.Compare(a.Disk, b.Disk) })
		r.Pools = append(r.Pools, *p)
	}
	slices.SortFunc(r.Pools, func(a, b Pool) int { return strings.Compare(a.Machine+"/"+a.Name, b.Machine+"/"+b.Name) })
	slices.SortFunc(r.Volumes, func(a, b Volume) int {
		return strings.Compare(a.Unit+"/"+a.App+"/"+a.Name, b.Unit+"/"+b.App+"/"+b.Name)
	})
	return r, nil
}

// volume reads a dataset's labels: an environment's volume is
// <pool>/ns/<unit>/stacks/<label>/<label>.<unit>.<volume>, a share
// <pool>/ns/<unit>/shares/<unit>.shares.<share>. Only the volumes
// themselves count, not their parents.
func volume(l map[string]string) (Volume, bool) {
	ds := l["dataset"]
	parts := strings.Split(ds, "/")
	if len(parts) < 5 || parts[1] != "ns" {
		return Volume{}, false
	}
	v := Volume{Unit: l["unit"], Kind: l["kind"], Machine: l["machine"], Pool: parts[0], Dataset: ds}
	last := parts[len(parts)-1]
	switch {
	case v.Kind == "app" && len(parts) == 6 && parts[3] == "stacks":
		i := strings.LastIndex(last, ".")
		if i < 0 || !strings.HasPrefix(last, parts[4]+".") {
			return Volume{}, false
		}
		v.App, v.Name = last[:i], last[i+1:]
	case v.Kind == "share" && len(parts) == 5 && parts[3] == "shares":
		v.Name = strings.TrimPrefix(last, v.Unit+".shares.")
	default:
		return Volume{}, false
	}
	return v, true
}

// ForUnits keeps the volumes of the units named; every pool stays, as
// what a machine has is the installation's, not a unit's. nil keeps all.
func (r Report) ForUnits(units map[string]bool) Report {
	if units == nil {
		return r
	}
	out := Report{Pools: r.Pools}
	for _, v := range r.Volumes {
		if units[v.Unit] {
			out.Volumes = append(out.Volumes, v)
		}
	}
	return out
}

// Drives says what a pool is made of, the same disks counted once:
// "Samsung SSD 9100 PRO 2TB (nvme, PCIe 5 x4)", "WD Red ×2, ...".
func (p Pool) Drives() string {
	var order []string
	n := map[string]int{}
	for _, d := range p.Disks {
		s := d.Model
		if s == "" {
			s = d.Disk
		}
		if d.Kind != "file" {
			s += " (" + d.Kind
			if d.Link != "" {
				s += ", " + d.Link
			}
			s += ")"
		}
		if n[s] == 0 {
			order = append(order, s)
		}
		n[s]++
	}
	for i, s := range order {
		if n[s] > 1 {
			order[i] = fmt.Sprintf("%s ×%d", s, n[s])
		}
	}
	if len(order) == 0 {
		return "no disks known yet"
	}
	return strings.Join(order, ", ")
}

// Size writes bytes for people: 1.5 GiB.
func Size(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	f, i := float64(b), 0
	for f >= unit && i < 5 {
		f /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", f, "KMGTP"[i-1])
}

// Text is the report for an agent: the pools with their drives, then each
// volume with its pool.
func (r Report) Text() string {
	var b strings.Builder
	b.WriteString("Pools (machine/pool: class, drives, use, health):\n")
	if len(r.Pools) == 0 {
		b.WriteString("  none known yet: the zfs pods report every minute\n")
	}
	for _, p := range r.Pools {
		fmt.Fprintf(&b, "  %s/%s: %s, %s, %s of %s used, %s\n", p.Machine, p.Name, p.Class, p.Drives(), Size(p.Allocated), Size(p.Size), p.Health)
	}
	b.WriteString("Volumes (unit, app or share, volume: machine/pool, used of quota):\n")
	if len(r.Volumes) == 0 {
		b.WriteString("  none\n")
	}
	for _, v := range r.Volumes {
		what := v.App
		if v.Kind == "share" {
			what = "share"
		}
		q := "no quota"
		if v.Quota > 0 {
			q = "of " + Size(v.Quota)
		}
		fmt.Fprintf(&b, "  %s, %s, %s: %s/%s, %s %s\n", v.Unit, what, v.Name, v.Machine, v.Pool, Size(v.Used), q)
	}
	return b.String()
}
