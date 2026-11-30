package agents

import (
	"fmt"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

// What a unit lets other units use of it is in publishes.yaml of its
// config, changed by pull request like the rest, so its admins decide what
// leaves it (docs/ontology.md, Links between units):
//
//	- releases: app          # the releases of the repo app
//	  to: [website]          # may start routines of these units
//
// A routine of website with on_release {unit: todo, repo: app} runs only
// while todo's publishes.yaml names website for app.

// PublishesFile is the file in a unit's config repo.
const PublishesFile = "publishes.yaml"

// Publish is one entry of publishes.yaml: a repo's releases, or a share.
//
//   - share: movies          # the unit's share movies
//     to: [cinema]           # may mount it, read-only; ["*"]: every unit
//     write: false           # true: they may write to it too
type Publish struct {
	Releases string   `yaml:"releases"` // a repo of the unit
	Share    string   `yaml:"share"`    // a share of the unit
	Write    bool     `yaml:"write"`    // others may write to the share, not only read it
	To       []string `yaml:"to"`       // units; "*" for every unit
}

// shareName is a share's name, as a stack names it.
var shareName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ParsePublishes reads publishes.yaml; why says what is wrong with it.
func ParsePublishes(data []byte) (out []Publish, why []string) {
	var ps []Publish
	if err := yaml.Unmarshal(data, &ps); err != nil {
		return nil, []string{fmt.Sprintf("%s: %v", PublishesFile, err)}
	}
	for i, p := range ps {
		at := fmt.Sprintf("%s[%d]", PublishesFile, i)
		switch {
		case (p.Releases == "") == (p.Share == ""):
			why = append(why, at+": one of releases (a repo of this unit) and share (one of its shares)")
			continue
		case p.Releases != "" && !repoName.MatchString(p.Releases):
			why = append(why, at+": releases names a repo of this unit")
			continue
		case p.Share != "" && !shareName.MatchString(p.Share):
			why = append(why, at+": share names a share of this unit, e.g. media")
			continue
		case p.Releases != "" && p.Write:
			why = append(why, at+": write is for shares")
			continue
		}
		if len(p.To) == 0 {
			why = append(why, at+": to names the units it goes to")
			continue
		}
		ok := true
		for _, u := range p.To {
			if u != "*" && !person.MatchString(u) {
				why = append(why, fmt.Sprintf("%s: %q is not a unit", at, u))
				ok = false
			}
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, why
}

// PublishesReleases tells whether ps let unit's routines start on the
// releases of repo.
func PublishesReleases(ps []Publish, repo, unit string) bool {
	return slices.ContainsFunc(ps, func(p Publish) bool { return p.Releases != "" && p.Releases == repo && reaches(p, unit) })
}

// PublishesShare tells whether ps let unit mount share, and write to it.
func PublishesShare(ps []Publish, share, unit string) (ok, write bool) {
	for _, p := range ps {
		if p.Share != "" && p.Share == share && reaches(p, unit) {
			ok, write = true, write || p.Write
		}
	}
	return ok, write
}

// reaches tells whether p goes to unit.
func reaches(p Publish, unit string) bool {
	return slices.Contains(p.To, unit) || slices.Contains(p.To, "*")
}
