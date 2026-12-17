package stack

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// MirrorsFile in a unit's config names its repos' copies elsewhere, e.g.
// on GitHub (docs/ideas.md, Repos kept in step with GitHub): the Git server stays
// the master and pushes every branch and tag there after each push.
const MirrorsFile = "mirrors.yaml"

// Mirrors is mirrors.yaml.
type Mirrors struct {
	Mirrors []Mirror `yaml:"mirrors"`
}

// Mirror is one repo's copy elsewhere.
type Mirror struct {
	Repo     string        `yaml:"repo"`     // a repo of the unit
	To       string        `yaml:"to"`       // https://github.com/<owner>/<repo>.git
	Token    string        `yaml:"token"`    // the unit's secret with a token that may push there
	Username string        `yaml:"username"` // who the token is of; "git" if empty
	Raw      string        `yaml:"every"`    // besides after each push; 8h if empty
	Every    time.Duration `yaml:"-"`
}

var mirrorRepo = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// ParseMirrors reads mirrors.yaml and checks it.
func ParseMirrors(data []byte) (*Mirrors, error) {
	var m Mirrors
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("not a list of mirrors: %w", err)
	}
	var why []error
	seen := map[string]bool{}
	for i := range m.Mirrors {
		mr := &m.Mirrors[i]
		at := fmt.Sprintf("mirrors[%d]", i)
		u, err := url.Parse(mr.To)
		switch {
		case !mirrorRepo.MatchString(mr.Repo) || mr.Repo == ConfigRepoName:
			why = append(why, fmt.Errorf("%s: repo names a repo of this unit, not config", at))
		case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") == "":
			why = append(why, fmt.Errorf("%s: to is the https address of the copy, without a password in it, e.g. https://github.com/<owner>/<repo>.git", at))
		case !fileName.MatchString(mr.Token):
			why = append(why, fmt.Errorf("%s: token names a secret of this unit with a token that may push there", at))
		case seen[mr.Repo+" "+mr.To]:
			why = append(why, fmt.Errorf("%s: %s goes to %s twice", at, mr.Repo, mr.To))
		}
		seen[mr.Repo+" "+mr.To] = true
		if mr.Username == "" {
			mr.Username = "git"
		}
		if mr.Raw == "" {
			mr.Raw = "8h"
		}
		d, err := time.ParseDuration(mr.Raw)
		if err != nil || d < 10*time.Minute {
			why = append(why, fmt.Errorf("%s: every is a duration of at least 10m, like 8h", at))
		}
		mr.Every = d
	}
	return &m, errors.Join(why...)
}

// ConfigRepoName is a unit's config repo, which is never mirrored: it
// holds its secrets, encrypted, and its members.
const ConfigRepoName = "config"
