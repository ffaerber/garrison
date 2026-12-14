package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// PoolsFile is garrison/config's file of the machines' pools, which root
// admins change (docs/storage.md, "Pools by kind of disk").
const PoolsFile = "storage/pools.yaml"

// Pools are the ZFS pools the deployer makes, besides the installer's.
type Pools struct {
	Pools []PoolSpec `yaml:"pools"`
}

// PoolSpec is a pool of Machine on Disks, by their stable names in
// /dev/disk/by-id. Making it erases them: a disk that holds anything
// (partitions, a filesystem, an old pool) is used only if Erase names it
// too, so a person confirms each by its name.
type PoolSpec struct {
	Machine string   `yaml:"machine"`
	Name    string   `yaml:"name"`
	Class   string   `yaml:"class,omitempty"`  // nvme, ssd or hdd; else from the name
	Layout  string   `yaml:"layout,omitempty"` // "" (one disk), mirror, raidz1, raidz2
	Disks   []string `yaml:"disks"`
	Erase   []string `yaml:"erase,omitempty"`
	Label   string   `yaml:"label,omitempty"`
}

// Classes are the kinds of disk a pool is made of, fastest first.
var Classes = []string{"nvme", "ssd", "hdd"}

// layouts: how many disks each layout needs at least.
var layouts = map[string]int{"": 1, "mirror": 2, "raidz1": 3, "raidz2": 4}

// diskID is a disk's name in /dev/disk/by-id; a file under
// /var/lib/garrison/disks/ stands for a disk in trials and tests.
var diskID = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._:+-]{0,200}|/var/lib/garrison/disks/[a-z0-9][a-z0-9._-]{0,60})$`)

// ClassOf is the pool's class: its own, or its name's first part (nvme-9100pro,
// hdd2), "" if neither is one.
func (p PoolSpec) ClassOf() string {
	if p.Class != "" {
		return p.Class
	}
	first, _, _ := strings.Cut(p.Name, "-")
	first = strings.TrimRight(first, "0123456789")
	if slices.Contains(Classes, first) {
		return first
	}
	return ""
}

// ParsePools reads storage/pools.yaml and checks it.
func ParsePools(data []byte) (*Pools, error) {
	var ps Pools
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&ps); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("not a list of pools: %w", err)
	}
	var why []error
	names, disks := map[string]bool{}, map[string]string{}
	for i, p := range ps.Pools {
		at := fmt.Sprintf("pools[%d]", i)
		if p.Name != "" {
			at += " (" + p.Name + ")"
		}
		if !nodeName.MatchString(p.Machine) {
			why = append(why, fmt.Errorf("%s: machine: %q is not a machine's name", at, p.Machine))
		}
		switch {
		case !poolName.MatchString(p.Name):
			why = append(why, fmt.Errorf("%s: name: lowercase letters, digits and hyphens, as nvme-9100pro or hdd", at))
		case p.Name == "garrison":
			why = append(why, fmt.Errorf("%s: garrison is the installer's pool, made by it", at))
		case names[p.Machine+"/"+p.Name]:
			why = append(why, fmt.Errorf("%s: %s has two pools called %s", at, p.Machine, p.Name))
		}
		names[p.Machine+"/"+p.Name] = true
		if p.Class != "" && !slices.Contains(Classes, p.Class) {
			why = append(why, fmt.Errorf("%s: class: one of %s", at, strings.Join(Classes, ", ")))
		} else if p.ClassOf() == "" {
			why = append(why, fmt.Errorf("%s: a class (nvme, ssd, hdd), or a name that starts with one", at))
		}
		least, ok := layouts[p.Layout]
		if !ok {
			why = append(why, fmt.Errorf("%s: layout: none for one disk, or mirror, raidz1 or raidz2", at))
		} else if len(p.Disks) < least || (p.Layout == "" && len(p.Disks) != 1) {
			want := "one disk"
			if p.Layout != "" {
				want = fmt.Sprintf("at least %d disks", least)
			}
			why = append(why, fmt.Errorf("%s: layout %q takes %s, not %d", at, p.Layout, want, len(p.Disks)))
		}
		for _, d := range p.Disks {
			if !diskID.MatchString(d) {
				why = append(why, fmt.Errorf("%s: disks: %q is not a name in /dev/disk/by-id, such as nvme-Samsung_SSD_990_PRO_2TB_S6Z2NJ0W123456", at, d))
			}
			if other, ok := disks[p.Machine+"/"+d]; ok {
				why = append(why, fmt.Errorf("%s: the disk %s is in %s already", at, d, other))
			}
			disks[p.Machine+"/"+d] = p.Name
		}
		for _, d := range p.Erase {
			if !slices.Contains(p.Disks, d) {
				why = append(why, fmt.Errorf("%s: erase: %s is not one of its disks", at, d))
			}
		}
	}
	return &ps, errors.Join(why...)
}
