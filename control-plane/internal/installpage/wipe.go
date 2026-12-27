package installpage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Machine is where the machine's disks are: /sys/class/block and /dev, or a
// test's.
type Machine struct{ Block, Dev string }

// partitions are the names of a disk's.
func (m Machine) partitions(disk string) []string {
	found, _ := filepath.Glob(filepath.Join(m.Block, disk, "*", "partition"))
	var out []string
	for _, f := range found {
		out = append(out, filepath.Base(filepath.Dir(f)))
	}
	return out
}

// Systems are the disks that hold a Talos installed before. Talos started
// from the stick goes on with its settings, so that it asks for none and
// tells no one its disks, until that disk is wiped.
func (m Machine) Systems() []Disk {
	all, _ := os.ReadDir(m.Block)
	var out []Disk
	for _, e := range all {
		var labels []string
		for _, p := range m.partitions(e.Name()) {
			b, _ := os.ReadFile(filepath.Join(m.Block, e.Name(), p, "uevent"))
			for l := range strings.Lines(string(b)) {
				if label, ok := strings.CutPrefix(strings.TrimSpace(l), "PARTNAME="); ok {
					labels = append(labels, label)
				}
			}
		}
		if !slices.Contains(labels, "STATE") || !slices.Contains(labels, "META") {
			continue
		}
		d := Disk{Dev: e.Name(), Holds: labels}
		if b, err := os.ReadFile(filepath.Join(m.Block, e.Name(), "device", "model")); err == nil {
			d.Model = strings.TrimSpace(string(b))
		}
		if n, err := m.sectors(e.Name(), "size"); err == nil {
			d.Size = size(uint64(n) * 512)
		}
		out = append(out, d)
	}
	return out
}

// sectors reads a number of 512-byte sectors, whatever the disk's own are.
func (m Machine) sectors(path ...string) (int64, error) {
	b, err := os.ReadFile(filepath.Join(append([]string{m.Block}, path...)...))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

// Wipe makes a disk empty: the first and last megabyte of it and of each of
// its partitions. That is where partition tables, filesystems and ZFS (which
// keeps its labels at both ends) say what is there: with the partitions'
// too, a pool of before is not found again by a new partition at its place.
func (m Machine) Wipe(disk string) error {
	const mb = 1 << 20
	type span struct{ start, size int64 }
	n, err := m.sectors(disk, "size")
	if err != nil {
		return err
	}
	spans := []span{{0, n * 512}}
	for _, p := range m.partitions(disk) {
		start, err1 := m.sectors(disk, p, "start")
		size, err2 := m.sectors(disk, p, "size")
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		spans = append(spans, span{start * 512, size * 512})
	}
	f, err := os.OpenFile(filepath.Join(m.Dev, disk), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	// The partitions first: cut short, the disk still says that it holds
	// something.
	slices.Reverse(spans)
	for _, s := range spans {
		zero := make([]byte, min(mb, s.size))
		for _, at := range []int64{s.start, s.start + s.size - int64(len(zero))} {
			if _, err := f.WriteAt(zero, at); err != nil {
				_ = f.Close()
				return fmt.Errorf("wiping %s: %w", disk, err)
			}
		}
	}
	return errors.Join(f.Sync(), f.Close())
}
