package stack

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// OffsiteFile is garrison/config's file of off-site backups, which root
// admins change (docs/storage.md, Copies and backups).
const OffsiteFile = "storage/offsite.yaml"

// OffsitePrefix starts the names of garrison's secrets that off-site
// backups use: the repositories' passwords and their credentials.
const OffsitePrefix = "offsite-"

// Offsite is storage/offsite.yaml.
type Offsite struct {
	Offsite []Backup `yaml:"offsite"`
}

// Backup sends every machine's data, encrypted, to a restic repository.
type Backup struct {
	To       string        `yaml:"to"`       // the restic repository: s3:…, rest:…, b2:…
	Password string        `yaml:"password"` // garrison's secret offsite-…: the repository's password
	Env      string        `yaml:"env"`      // optional: garrison's secret offsite-… of KEY=VALUE lines, e.g. AWS_ACCESS_KEY_ID
	Raw      string        `yaml:"every"`
	Every    time.Duration `yaml:"-"`
	Keep     Keep          `yaml:"keep"`
}

// Keep is how many backups restic keeps, per day, week and month.
type Keep struct {
	Daily   int `yaml:"daily"`
	Weekly  int `yaml:"weekly"`
	Monthly int `yaml:"monthly"`
}

// ParseOffsite reads storage/offsite.yaml and checks it.
func ParseOffsite(data []byte) (*Offsite, error) {
	var o Offsite
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&o); err != nil {
		return nil, fmt.Errorf("not a list of off-site backups: %w", err)
	}
	var why []error
	for i := range o.Offsite {
		b := &o.Offsite[i]
		at := fmt.Sprintf("offsite[%d]", i)
		kind, _, _ := strings.Cut(b.To, ":")
		switch {
		case !strings.Contains(b.To, ":") || strings.ContainsAny(b.To, " \n") || (kind != "s3" && kind != "rest" && kind != "b2" && kind != "azure" && kind != "gs" && kind != "swift"):
			why = append(why, fmt.Errorf("%s: to is a restic repository, e.g. s3:https://s3.example.com/bucket/garrison or rest:https://backup.example.com/garrison", at))
		case !strings.HasPrefix(b.Password, OffsitePrefix) || !fileName.MatchString(b.Password):
			why = append(why, fmt.Errorf("%s: password names garrison's secret %s<name>, the repository's password", at, OffsitePrefix))
		case b.Env != "" && (!strings.HasPrefix(b.Env, OffsitePrefix) || !fileName.MatchString(b.Env)):
			why = append(why, fmt.Errorf("%s: env names garrison's secret %s<name>, with KEY=VALUE lines", at, OffsitePrefix))
		}
		d, err := time.ParseDuration(b.Raw)
		if err != nil || d < time.Hour {
			why = append(why, fmt.Errorf("%s: every is a duration of at least 1h, like 24h", at))
		}
		b.Every = d
		if b.Keep.Daily+b.Keep.Weekly+b.Keep.Monthly == 0 || b.Keep.Daily < 0 || b.Keep.Weekly < 0 || b.Keep.Monthly < 0 {
			why = append(why, fmt.Errorf("%s: keep says how many to keep: daily, weekly, monthly", at))
		}
	}
	return &o, errors.Join(why...)
}
