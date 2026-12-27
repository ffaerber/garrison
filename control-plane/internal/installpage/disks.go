package installpage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Disk is one the machine could be installed on.
type Disk struct {
	ID    string // its name in /dev/disk/by-id, which stays when sda and sdb change places
	Dev   string // nvme0n1
	Model string
	Kind  string // nvme, ssd or hdd
	Size  string // 2.0 TB
	Holds []string
}

// ReadDisks reads what `talosctl get disks` and `get discoveredvolumes` print
// as JSON: whole disks that can be written, by their most readable name, and
// what is on them.
func ReadDisks(disks, volumes io.Reader) ([]Disk, error) {
	holds := map[string][]string{}
	dec := json.NewDecoder(volumes)
	for {
		var v struct {
			Metadata struct {
				ID string `json:"id"`
			} `json:"metadata"`
			Spec struct {
				Parent string `json:"parent"`
				Name   string `json:"name"` // the filesystem's kind: ext4, zfs
				Label  string `json:"label"`
				Part   string `json:"partitionLabel"`
			} `json:"spec"`
		}
		if err := dec.Decode(&v); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("the disks' contents: %w", err)
		}
		on, what := v.Metadata.ID, v.Spec.Name
		if v.Spec.Parent != "" {
			on = strings.TrimPrefix(v.Spec.Parent, "/dev/")
			if what == "" {
				what = "a partition"
			}
		}
		if label := strings.TrimSpace(v.Spec.Label + " " + v.Spec.Part); what != "" && label != "" {
			what += " (" + label + ")"
		}
		if what != "" {
			holds[on] = append(holds[on], what)
		}
	}
	var out []Disk
	dec = json.NewDecoder(disks)
	for {
		var d struct {
			Metadata struct {
				ID string `json:"id"`
			} `json:"metadata"`
			Spec struct {
				Size       uint64   `json:"size"`
				Model      string   `json:"model"`
				Transport  string   `json:"transport"`
				Rotational bool     `json:"rotational"`
				Readonly   bool     `json:"readonly"`
				CDROM      bool     `json:"cdrom"`
				Symlinks   []string `json:"symlinks"`
			} `json:"spec"`
		}
		if err := dec.Decode(&d); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("the disks: %w", err)
		}
		id := byID(d.Spec.Symlinks)
		if d.Spec.CDROM || d.Spec.Readonly || d.Spec.Size < 8e9 || id == "" {
			continue
		}
		kind := "ssd"
		switch {
		case d.Spec.Transport == "nvme":
			kind = "nvme"
		case d.Spec.Rotational:
			kind = "hdd"
		}
		out = append(out, Disk{ID: id, Dev: d.Metadata.ID, Model: strings.TrimSpace(d.Spec.Model), Kind: kind,
			Size: size(d.Spec.Size), Holds: holds[d.Metadata.ID]})
	}
	return out, nil
}

// byID is the most readable of a disk's names in /dev/disk/by-id: one of
// its model and serial number before one of only a number.
func byID(links []string) string {
	var ids []string
	for _, l := range links {
		if id, ok := strings.CutPrefix(l, "/dev/disk/by-id/"); ok {
			ids = append(ids, id)
		}
	}
	number := func(id string) int {
		if strings.HasPrefix(id, "wwn-") || strings.HasPrefix(id, "nvme-eui.") || strings.HasPrefix(id, "nvme-nvme.") {
			return 1
		}
		return 0
	}
	slices.SortFunc(ids, func(a, b string) int {
		if n := number(a) - number(b); n != 0 {
			return n
		}
		if n := len(a) - len(b); n != 0 {
			return n
		}
		return strings.Compare(a, b)
	})
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func size(b uint64) string {
	if b >= 1e12 {
		return fmt.Sprintf("%.1f TB", float64(b)/1e12)
	}
	return fmt.Sprintf("%.0f GB", float64(b)/1e9)
}
