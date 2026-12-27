package storage

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"garrison/control-plane/internal/stack"
)

// Spare is a whole disk of a machine that nothing uses: in no pool, not
// mounted. Garrison never takes one by itself: it says that it is there, and
// a root admin asks for a pool on it (docs/storage.md, "A new disk").
type Spare struct {
	Machine string `json:"machine"`
	Disk    string `json:"disk"`  // its device, sda
	ID      string `json:"id"`    // its name in /dev/disk/by-id; empty: no pool can be made of it
	Model   string `json:"model"` // as the disk says it
	Kind    string `json:"kind"`  // nvme, ssd or hdd
	Size    int64  `json:"size"`
	Holds   string `json:"holds"` // "2 partitions: ntfs, ext4"; empty for an empty disk
}

// Name is the disk for people: its model, else its device.
func (s Spare) Name() string { return cmp.Or(s.Model, s.Disk) }

// ErrRefused is a pool that cannot be asked for as it stands.
var ErrRefused = errors.New("this pool cannot be made")

// PoolAsk is the pool a person asks for from the Storage page.
type PoolAsk struct {
	Machine string   `json:"machine"`
	Disks   []string `json:"disks"`          // names in /dev/disk/by-id
	Layout  string   `json:"layout"`         // as pools.yaml's
	Name    string   `json:"name,omitempty"` // suggested if empty
	// Erase names the disks holding something that the person agreed to erase.
	Erase []string `json:"erase,omitempty"`
}

// Plan is the pool asked for as an entry of pools.yaml: of spare disks of
// one machine only, each that holds something agreed to be erased. taken are
// the machine's pools asked for already, which may not be made yet.
func (r Report) Plan(ask PoolAsk, taken []stack.PoolSpec) (stack.PoolSpec, error) {
	p := stack.PoolSpec{Machine: ask.Machine, Layout: ask.Layout, Disks: ask.Disks, Name: ask.Name}
	names := map[string]bool{InstallerPool: true}
	for _, have := range r.Pools {
		if have.Machine == ask.Machine {
			names[have.Name] = true
		}
	}
	for _, t := range taken {
		if t.Machine != ask.Machine {
			continue
		}
		names[t.Name] = true
		for _, d := range ask.Disks {
			if slices.Contains(t.Disks, d) {
				return p, fmt.Errorf("%w: the disk %s is asked for already, for the pool %s", ErrRefused, d, t.Name)
			}
		}
	}
	if len(ask.Disks) == 0 {
		return p, fmt.Errorf("%w: choose at least one disk", ErrRefused)
	}
	var disks []Spare
	for _, id := range ask.Disks {
		i := slices.IndexFunc(r.Spares, func(s Spare) bool { return s.Machine == ask.Machine && s.ID != "" && s.ID == id })
		if i < 0 {
			return p, fmt.Errorf("%w: %s has no unused disk %s", ErrRefused, ask.Machine, id)
		}
		s := r.Spares[i]
		if s.Holds != "" {
			if !slices.Contains(ask.Erase, id) {
				return p, fmt.Errorf("%w: %s (%s) holds %s: agree to erase it, or leave it out", ErrRefused, s.Name(), s.Disk, s.Holds)
			}
			p.Erase = append(p.Erase, id)
		}
		disks = append(disks, s)
	}
	class := disks[0].Kind
	for _, s := range disks { // the slowest: Classes are fastest first
		if slices.Index(stack.Classes, s.Kind) > slices.Index(stack.Classes, class) {
			class = s.Kind
		}
	}
	if p.Name == "" {
		p.Name = freeName(poolName(class, disks), names)
	} else if names[p.Name] {
		return p, fmt.Errorf("%w: %s has a pool %s already", ErrRefused, ask.Machine, p.Name)
	}
	if p.ClassOf() != class {
		p.Class = class
	}
	return p, nil
}

// freeName is name, or with the first number that is not taken: hdd2,
// nvme-9100pro-2.
func freeName(name string, taken map[string]bool) string {
	sep := ""
	if strings.Contains(name, "-") {
		sep = "-"
	}
	for n := 2; taken[name]; n++ {
		if next := fmt.Sprintf("%s%s%d", name, sep, n); !taken[next] {
			return next
		}
	}
	return name
}

var (
	// notInName are the words of a model that a pool's name leaves out:
	// makers, what every disk is, and its size.
	notInName = regexp.MustCompile(`^(samsung|wd|wdc|western|digital|seagate|crucial|kingston|toshiba|hitachi|hgst|intel|micron|sandisk|corsair|ata|ssd|hdd|nvme|harddisk|disk|black|blue|red|[0-9.]+[gt]b?)$`)
	notAlnum  = regexp.MustCompile(`[^a-z0-9]+`)
)

// poolName is what a pool of the disks is called (docs/storage.md, "Names"):
// its class, and for one disk its model too, nvme-9100pro.
func poolName(class string, disks []Spare) string {
	if len(disks) != 1 {
		return class
	}
	name := ""
	for _, w := range strings.FieldsFunc(strings.ToLower(disks[0].Model), func(c rune) bool { return c == ' ' || c == '_' }) {
		w, _, _ = strings.Cut(w, "-") // WD40EFPX-68C6CN0: the rest is the maker's own
		if w = notAlnum.ReplaceAllString(w, ""); w != "" && !notInName.MatchString(w) && len(name)+len(w) <= 20 {
			name += w
		}
	}
	if name == "" {
		return class
	}
	return class + "-" + name
}

// spareText is the machines' unused disks for an agent.
func (r Report) spareText() string {
	if len(r.Spares) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Unused disks (in no pool; a root admin can have a pool made of them on the Storage page):\n")
	for _, s := range r.Spares {
		fmt.Fprintf(&b, "  %s: %s\n", s.Machine, s.Text())
	}
	return b.String()
}

// Text says the disk in a line: "WD Red (hdd, 3.6 TiB, sda), empty".
func (s Spare) Text() string {
	holds := "empty"
	if s.Holds != "" {
		holds = "holding " + s.Holds
	}
	return fmt.Sprintf("%s (%s, %s, %s), %s", s.Name(), s.Kind, Size(s.Size), s.Disk, holds)
}
