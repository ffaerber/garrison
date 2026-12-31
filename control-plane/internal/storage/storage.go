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
	// State is ZFS's: ONLINE, DEGRADED, FAULTED, REMOVED or UNAVAIL; empty
	// while not known.
	State string `json:"state"`
	// Errors are ZFS's read, write and checksum errors of the disk.
	Errors int64 `json:"errors"`
	// KernelErrors are the kernel's I/O errors and NVMe timeouts, resets
	// and failures since boot: a drive that drops off its bus shows here,
	// not in SMART.
	KernelErrors int64  `json:"kernel_errors"`
	SMART        *SMART `json:"smart,omitempty"` // nil: not read (no smartctl, a file, a sleeping HDD)
	// Problems is Trouble, for the Storage page; empty when all is well.
	Problems []string `json:"trouble"`
}

// SMART is what a drive says of itself; -1 where it does not say.
type SMART struct {
	Healthy     bool    `json:"healthy"`
	Wear        float64 `json:"wear"`  // percent of its rated writes used
	Spare       float64 `json:"spare"` // NVMe's spare blocks left, percent
	MediaErrors int64   `json:"media_errors"`
	ErrorLog    int64   `json:"error_log"`
	Temperature float64 `json:"temperature"`
}

// Pool is a ZFS pool of a machine.
type Pool struct {
	Machine   string `json:"machine"`
	Name      string `json:"name"`
	Class     string `json:"class"` // the kind of its slowest disk
	Health    string `json:"health"`
	Size      int64  `json:"size"`
	Allocated int64  `json:"allocated"`
	// Reserved is room kept free for the pool's headroom and the platform
	// (docs/storage.md, "Space"); apps cannot take it.
	Reserved int64  `json:"reserved"`
	Disks    []Disk `json:"disks"`
	// Risk says, in plain words, what is lost if one drive fails: a pool of
	// one disk with no copy of its data on another machine. Empty if none.
	Risk string `json:"risk,omitempty"`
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
	Used    int64  `json:"used"`      // with its snapshots
	Live    int64  `json:"live"`      // its data alone, what the quota caps
	Snaps   int64  `json:"snapshots"` // what only its snapshots hold
	Quota   int64  `json:"quota"`     // its size; 0: none
}

// Report is where everything is.
type Report struct {
	Pools   []Pool   `json:"pools"`
	Volumes []Volume `json:"volumes"`
	Spares  []Spare  `json:"spares"` // disks nothing uses, for root admins
}

// sample is one series of an instant query.
type sample struct {
	Labels map[string]string
	Value  float64
}

// query runs an instant PromQL query. A machine's reporter that was replaced
// (a restart gives its pod a new address) stays in the answers beside the new
// one for up to five minutes: the same series from both is one, with the
// larger value.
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
	at := map[string]int{} // where a series is in s, by its labels
	for _, r := range out.Data.Result {
		v := 0.0
		if len(r.Value) == 2 {
			if str, ok := r.Value[1].(string); ok {
				v, _ = strconv.ParseFloat(str, 64)
			}
		}
		delete(r.Metric, "instance")
		delete(r.Metric, "job")
		k := fmt.Sprint(r.Metric) // maps print sorted by key
		if i, ok := at[k]; ok {
			s[i].Value = max(s[i].Value, v)
			continue
		}
		at[k] = len(s)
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
		// Once, also if a restart changed what is said of it (its link).
		if !slices.ContainsFunc(p.Disks, func(d Disk) bool { return d.Disk == l["disk"] }) {
			p.Disks = append(p.Disks, Disk{Disk: l["disk"], ID: l["id"], Model: l["model"], Kind: l["kind"], Link: l["link"]})
		}
	}
	// each calls f with every disk of a machine's pools named so.
	each := func(l map[string]string, f func(*Disk)) {
		for _, p := range pools {
			if p.Machine != l["machine"] || (l["pool"] != "" && p.Name != l["pool"]) {
				continue
			}
			for i := range p.Disks {
				if p.Disks[i].Disk == l["disk"] {
					f(&p.Disks[i])
				}
			}
		}
	}
	for _, s := range get("garrison_zfs_pool_disk_online") {
		each(s.Labels, func(d *Disk) { d.State = s.Labels["state"] })
	}
	for _, s := range get("garrison_zfs_pool_disk_errors") {
		each(s.Labels, func(d *Disk) { d.Errors += int64(s.Value) })
	}
	for _, s := range get("garrison_disk_kernel_errors") {
		each(s.Labels, func(d *Disk) { d.KernelErrors = int64(s.Value) })
	}
	smart := func(d *Disk) *SMART {
		if d.SMART == nil {
			d.SMART = &SMART{Wear: -1, Spare: -1, MediaErrors: -1, ErrorLog: -1, Temperature: -1}
		}
		return d.SMART
	}
	for _, s := range get("garrison_disk_smart_healthy") {
		each(s.Labels, func(d *Disk) { smart(d).Healthy = s.Value == 1 })
	}
	for name, set := range map[string]func(*SMART, float64){
		"wear_percent":        func(m *SMART, v float64) { m.Wear = v },
		"spare_percent":       func(m *SMART, v float64) { m.Spare = v },
		"media_errors":        func(m *SMART, v float64) { m.MediaErrors = int64(v) },
		"error_log_entries":   func(m *SMART, v float64) { m.ErrorLog = int64(v) },
		"temperature_celsius": func(m *SMART, v float64) { m.Temperature = v },
	} {
		for _, s := range get("garrison_disk_smart_" + name) {
			each(s.Labels, func(d *Disk) {
				if d.SMART != nil {
					set(d.SMART, s.Value)
				}
			})
		}
	}
	for _, s := range get("garrison_disk_spare_bytes") {
		l := s.Labels
		if slices.ContainsFunc(r.Spares, func(x Spare) bool { return x.Machine == l["machine"] && x.Disk == l["disk"] }) {
			continue
		}
		r.Spares = append(r.Spares, Spare{Machine: l["machine"], Disk: l["disk"], ID: l["id"], Model: l["model"], Kind: l["kind"], Size: int64(s.Value), Holds: l["holds"]})
	}
	of := func(metric string) map[string]int64 {
		m := map[string]int64{}
		for _, s := range get(metric + `{kind=~"app|share"}`) {
			m[s.Labels["machine"]+"/"+s.Labels["dataset"]] = int64(s.Value)
		}
		return m
	}
	quota, live, snaps := of("garrison_zfs_dataset_quota_bytes"), of("garrison_zfs_dataset_live_bytes"), of("garrison_zfs_dataset_snapshots_bytes")
	for _, s := range get(`garrison_zfs_dataset_used_bytes{kind=~"app|share"}`) {
		if v, ok := volume(s.Labels); ok {
			k := v.Machine + "/" + v.Dataset
			v.Used, v.Quota, v.Snaps = int64(s.Value), quota[k], snaps[k]
			v.Live = v.Used - v.Snaps
			if n, ok := live[k]; ok {
				v.Live = n
			}
			r.Volumes = append(r.Volumes, v)
		}
	}
	for _, s := range get("garrison_zfs_dataset_reserved_bytes") {
		name, _, _ := strings.Cut(s.Labels["dataset"], "/")
		if p := pools[s.Labels["machine"]+"/"+name]; p != nil {
			p.Reserved += int64(s.Value)
		}
	}
	if err != nil {
		return Report{}, err
	}
	// Machines whose data another machine keeps a copy of: datasets
	// <pool>/copies/<machine>/... there (storage/copies.yaml).
	copied := map[string]bool{}
	for _, s := range get(`garrison_zfs_dataset_used_bytes{kind="copy"}`) {
		if parts := strings.Split(s.Labels["dataset"], "/"); len(parts) >= 3 && parts[1] == "copies" && parts[2] != s.Labels["machine"] {
			copied[parts[2]] = true
		}
	}
	for _, p := range pools {
		slices.SortFunc(p.Disks, func(a, b Disk) int { return strings.Compare(a.Disk, b.Disk) })
		for i := range p.Disks {
			p.Disks[i].Problems = p.Disks[i].Trouble()
		}
		p.Risk = p.risk(copied[p.Machine])
		r.Pools = append(r.Pools, *p)
	}
	slices.SortFunc(r.Pools, func(a, b Pool) int { return strings.Compare(a.Machine+"/"+a.Name, b.Machine+"/"+b.Name) })
	slices.SortFunc(r.Spares, func(a, b Spare) int { return strings.Compare(a.Machine+"/"+a.Disk, b.Machine+"/"+b.Disk) })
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

// ForUnits keeps the volumes of the units named, none for nil, and leaves
// out the unused disks, which are the root admins'; every pool stays, as what a machine has is the installation's, not a unit's.
func (r Report) ForUnits(units map[string]bool) Report {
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

// InstallerPool is the pool the installer makes, the only one copies take.
const InstallerPool = "garrison"

// risk is the pool's Risk; copied tells whether another machine keeps a
// copy of its machine's data, which copies take from the installer's pool
// only.
func (p Pool) risk(copied bool) string {
	if len(p.Disks) != 1 {
		return ""
	}
	switch {
	case p.Name == InstallerPool && copied:
		return ""
	case p.Name == InstallerPool:
		return "one disk, and no copy of its data on another machine: if the drive fails, its data is gone. Copies to another machine: storage/copies.yaml"
	}
	return "one disk, and copies to another machine take only the pool " + InstallerPool + ": if the drive fails, its data is gone. A mirror needs a second disk (storage/pools.yaml)"
}

// Trouble is what is wrong with the pool, in plain words: its health if
// not ONLINE, and each disk's trouble. Empty if all is well.
func (p Pool) Trouble() []string {
	var t []string
	if p.Health != "" && p.Health != "ONLINE" {
		t = append(t, "the pool is "+p.Health)
	}
	for _, d := range p.Disks {
		name := d.Model
		if name == "" {
			name = d.Disk
		}
		for _, why := range d.Trouble() {
			t = append(t, name+": "+why)
		}
	}
	return t
}

// Trouble says in plain words what is wrong with the disk, nothing when
// all is well: its state in ZFS first, then errors, then what SMART says.
func (d Disk) Trouble() []string {
	var t []string
	switch d.State {
	case "", "ONLINE":
	case "REMOVED", "UNAVAIL":
		t = append(t, d.State+": the machine lost this drive; often one that dropped off its bus, back after a power cycle (then zpool clear and a scrub)")
	default:
		t = append(t, d.State+" in ZFS")
	}
	if d.Errors > 0 {
		t = append(t, fmt.Sprintf("%d read, write or checksum errors in ZFS", d.Errors))
	}
	if d.KernelErrors > 0 {
		msg := fmt.Sprintf("%d kernel errors since boot", d.KernelErrors)
		if d.Kind == "nvme" {
			msg += " (timeouts, resets or I/O errors: an NVMe drive that drops out is often fixed by disabling its power saving, nvme_core.default_ps_max_latency_us=0 pcie_aspm=off)"
		}
		t = append(t, msg)
	}
	if m := d.SMART; m != nil {
		if !m.Healthy {
			t = append(t, "SMART says it is failing")
		}
		if m.MediaErrors > 0 {
			t = append(t, fmt.Sprintf("%d media errors in SMART", m.MediaErrors))
		}
		if m.Wear >= 90 {
			t = append(t, fmt.Sprintf("%.0f%% of its rated writes used", m.Wear))
		}
		if m.Spare >= 0 && m.Spare <= 10 {
			t = append(t, fmt.Sprintf("%.0f%% spare blocks left", m.Spare))
		}
		if m.Temperature >= 70 {
			t = append(t, fmt.Sprintf("%.0f °C", m.Temperature))
		}
	}
	return t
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
		fmt.Fprintf(&b, "  %s/%s: %s, %s, %s of %s used", p.Machine, p.Name, p.Class, p.Drives(), Size(p.Allocated), Size(p.Size))
		if p.Reserved > 0 {
			fmt.Fprintf(&b, " (%s kept free for headroom and the platform)", Size(p.Reserved))
		}
		fmt.Fprintf(&b, ", %s\n", p.Health)
		if p.Risk != "" {
			fmt.Fprintf(&b, "    at risk: %s\n", p.Risk)
		}
		for _, d := range p.Disks {
			if t := d.Trouble(); len(t) > 0 {
				name := d.Model
				if name == "" {
					name = d.Disk
				}
				fmt.Fprintf(&b, "    trouble with %s (%s): %s\n", name, d.Disk, strings.Join(t, "; "))
			}
		}
	}
	b.WriteString(r.spareText())
	b.WriteString("Volumes (unit, app or share, volume: machine/pool, its data of its size, and its snapshots apart):\n")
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
		fmt.Fprintf(&b, "  %s, %s, %s: %s/%s, %s %s", v.Unit, what, v.Name, v.Machine, v.Pool, Size(v.Live), q)
		if v.Snaps > 0 {
			fmt.Fprintf(&b, ", snapshots %s", Size(v.Snaps))
		}
		b.WriteString("\n")
	}
	return b.String()
}
