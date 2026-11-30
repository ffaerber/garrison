package stack

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// CopiesFile is garrison/config's file of copies between machines, which
// root admins change (docs/storage.md, Copies and backups).
const CopiesFile = "storage/copies.yaml"

// Copies limits.
const (
	MinCopyEvery = 10 * time.Minute
	MaxCopyKeep  = 500
)

// Copies are the copies of machines' data the deployer makes.
type Copies struct {
	Copies []Copy `yaml:"copies"`
}

// Copy sends the data of the machines From (every other one if empty)
// to the pool of the machine To, every so often, keeping Keep copies.
type Copy struct {
	From  []string      `yaml:"from,omitempty"`
	To    CopyTarget    `yaml:"to"`
	Raw   string        `yaml:"every"`
	Every time.Duration `yaml:"-"`
	Keep  int           `yaml:"keep"`
}

// CopyTarget is a machine and its pool; garrison, the installer's, if empty.
type CopyTarget struct {
	Machine string `yaml:"machine"`
	Pool    string `yaml:"pool,omitempty"`
}

var poolName = nodeName

// ParseCopies reads storage/copies.yaml and checks it.
func ParseCopies(data []byte) (*Copies, error) {
	var c Copies
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("not a list of copies: %w", err)
	}
	var why []error
	for i := range c.Copies {
		cp := &c.Copies[i]
		at := fmt.Sprintf("copies[%d]", i)
		if cp.To.Pool == "" {
			cp.To.Pool = "garrison"
		}
		if !nodeName.MatchString(cp.To.Machine) || !poolName.MatchString(cp.To.Pool) {
			why = append(why, fmt.Errorf("%s: to needs a machine, and its pool if not garrison", at))
		}
		for _, f := range cp.From {
			if !nodeName.MatchString(f) {
				why = append(why, fmt.Errorf("%s: from: %q is not a machine's name", at, f))
			}
		}
		d, err := time.ParseDuration(cp.Raw)
		switch {
		case err != nil:
			why = append(why, fmt.Errorf("%s: every: %q is not a duration like 1h", at, cp.Raw))
		case d < MinCopyEvery:
			why = append(why, fmt.Errorf("%s: every is at least %s", at, MinCopyEvery))
		}
		cp.Every = d
		if cp.Keep < 1 || cp.Keep > MaxCopyKeep {
			why = append(why, fmt.Errorf("%s: keep is how many copies stay, 1 to %d", at, MaxCopyKeep))
		}
	}
	return &c, errors.Join(why...)
}
