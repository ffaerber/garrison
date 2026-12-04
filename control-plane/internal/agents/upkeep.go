package agents

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Upkeep: what an app's repo needs regularly to stay alive (docs/agents.md,
// Upkeep). The repo says it in its upkeep.yaml: tasks for agents (on a
// schedule, on a push, when it went stale) and files that must stay fresh,
// which the deployer watches without an agent (UpkeepStale). It goes along
// with the repo: from its template, and to another unit in a transfer.
// The unit decides whether it runs and for whom, in upkeep.yaml of its
// config; without one it runs for the unit's first admin.

// UpkeepFile is the file, in an app's repo and in a unit's config.
const UpkeepFile = "upkeep.yaml"

// StaleAlert is the alert the deployer's freshness raises (garrison's
// prometheus rules); a task with on_stale starts on it.
const StaleAlert = "UpkeepStale"

// Upkeep is a repo's upkeep.yaml.
type Upkeep struct {
	Fresh []Fresh        `yaml:"fresh"`
	Tasks []UpkeepTask   `yaml:"tasks"`
	Tell  []UpkeepNotice `yaml:"tell,omitempty"` // not yet used: publishes.yaml says it today
}

// Fresh is a file that must change at least every Within (2d, 12h, 1w).
type Fresh struct {
	File   string        `yaml:"file"`
	Raw    string        `yaml:"within"`
	Within time.Duration `yaml:"-"`
}

// UpkeepTask is work an agent does for the repo, becoming a routine.
type UpkeepTask struct {
	Name     string   `yaml:"name"`     // the routine is upkeep-<repo>-<name>
	Agent    string   `yaml:"agent"`    // coder by default; with chain, its lead
	Chain    string   `yaml:"chain"`    // a chain of command, e.g. news-page
	Every    string   `yaml:"every"`    // e.g. 1d, 1w, 6h
	Schedule string   `yaml:"schedule"` // cron, as in routines.yaml
	OnPush   []string `yaml:"on_push"`  // paths of the repo whose change starts it
	OnStale  bool     `yaml:"on_stale"` // when one of its fresh files went stale
	Do       string   `yaml:"do"`       // the instruction, in words
}

// UpkeepNotice is reserved for telling other units of changes.
type UpkeepNotice struct {
	Unit string `yaml:"unit"`
	When string `yaml:"when"`
}

// UnitUpkeep is upkeep.yaml of a unit's config: whether its repos' upkeep
// runs (Off), only for some (Repos, empty for all) and for whom (Owner,
// the first admin if empty).
type UnitUpkeep struct {
	Off   bool     `yaml:"off"`
	Owner string   `yaml:"owner"`
	Repos []string `yaml:"repos"`
}

// DefaultUpkeepAgent does a task that names none: the one who changes code.
const DefaultUpkeepAgent = "coder"

var upkeepName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// ParseDays reads a span such as 2d, 1w, 12h or 30m.
func ParseDays(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(s, suffix); ok {
			v, err := strconv.Atoi(n)
			if err != nil || v <= 0 {
				return 0, fmt.Errorf("%q is not a span like 2d, 1w or 12h", s)
			}
			return time.Duration(v) * unit, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a span like 2d, 1w or 12h", s)
	}
	return d, nil
}

// ParseUpkeep reads a repo's upkeep.yaml and checks what it can alone;
// the routines it makes are checked with the unit's (Bindings).
func ParseUpkeep(data []byte) (*Upkeep, []string) {
	var u Upkeep
	if err := decodeStrict(string(data), &u); err != nil {
		return nil, []string{UpkeepFile + ": " + err.Error()}
	}
	var why []string
	for i := range u.Fresh {
		f := &u.Fresh[i]
		at := fmt.Sprintf("%s: fresh[%d]", UpkeepFile, i)
		if f.File == "" || strings.HasPrefix(f.File, "/") || strings.Contains(f.File, "..") {
			why = append(why, at+": file must name a file of the repo, e.g. news.yaml")
		}
		d, err := ParseDays(f.Raw)
		switch {
		case err != nil:
			why = append(why, at+": within: "+err.Error())
		case d < time.Hour:
			why = append(why, at+": within must be at least 1h")
		}
		f.Within = d
	}
	seen := map[string]bool{}
	for i, t := range u.Tasks {
		at := fmt.Sprintf("%s: tasks[%d]", UpkeepFile, i)
		if !upkeepName.MatchString(t.Name) || len(t.Name) > 20 {
			why = append(why, at+": name must be lowercase letters, digits and dashes, at most 20")
		} else if seen[t.Name] {
			why = append(why, fmt.Sprintf("%s: there are two tasks %q", at, t.Name))
		}
		seen[t.Name] = true
		if strings.TrimSpace(t.Do) == "" {
			why = append(why, at+": do says what to do, in words")
		}
		if t.OnStale && len(u.Fresh) == 0 {
			why = append(why, at+": on_stale needs a file in fresh that can go stale")
		}
		if t.Every != "" {
			if _, err := ParseDays(t.Every); err != nil {
				why = append(why, at+": every: "+err.Error())
			}
		}
	}
	return &u, why
}

// Routines are the routines the tasks of repo make, for owner: named
// upkeep-<repo>-<task>, each saying whose upkeep it is.
func (u *Upkeep) Routines(unit, repo, owner string) []Routine {
	var out []Routine
	for _, t := range u.Tasks {
		r := Routine{Agent: t.Agent, Chain: t.Chain, Name: "upkeep-" + repo + "-" + t.Name, Owner: owner, Schedule: t.Schedule,
			Task: fmt.Sprintf("Upkeep of %s/%s (its %s): %s", unit, repo, UpkeepFile, strings.TrimSpace(t.Do))}
		if r.Agent == "" && r.Chain == "" {
			r.Agent = DefaultUpkeepAgent
		}
		if t.Every != "" {
			if d, err := ParseDays(t.Every); err == nil {
				r.Raw = d.String()
			} else {
				r.Raw = t.Every // checkRoutines says why
			}
		}
		if len(t.OnPush) > 0 {
			r.OnPush = &Push{Repo: repo, Branch: "main", Paths: t.OnPush}
		}
		if t.OnStale {
			r.OnAlert = map[string]string{"alertname": StaleAlert, "repo": repo}
		}
		out = append(out, r)
	}
	return out
}

// ParseUnitUpkeep reads upkeep.yaml of a unit's config.
func ParseUnitUpkeep(data []byte) (UnitUpkeep, error) {
	var u UnitUpkeep
	if err := decodeStrict(string(data), &u); err != nil {
		return u, fmt.Errorf("%s: %w", UpkeepFile, err)
	}
	if u.Owner != "" && !person.MatchString(u.Owner) {
		return u, fmt.Errorf("%s: owner %q is not a person's name", UpkeepFile, u.Owner)
	}
	return u, nil
}

// RepoFiles reads the unit's other repos, for their upkeep.yaml; the files
// of a unit's config may have it (the gateway's do).
type RepoFiles interface {
	Unit() string
	Repos(ctx context.Context) ([]string, error)
	ReadRepo(ctx context.Context, repo, path string) (string, error)
}

// unitUpkeep reads what the unit's repos need (f, its config, as a
// RepoFiles): the routines their tasks make, each with the repo it keeps
// (repoOf, by routine name), for Bindings to check with the unit's own and
// to give a grant to propose into that repo with nobody watching, for the
// owner; the human in the loop decides whether it is merged, as for
// anything else.
func unitUpkeep(ctx context.Context, f Files) (routines []Routine, repoOf map[string]string, problems []string, err error) {
	rf, ok := f.(RepoFiles)
	if !ok {
		return nil, nil, nil, nil
	}
	repoOf = map[string]string{}
	var unit UnitUpkeep
	if raw, err := f.Read(ctx, UpkeepFile); err == nil {
		if unit, err = ParseUnitUpkeep([]byte(raw)); err != nil {
			return nil, nil, []string{err.Error()}, nil
		}
	} else if !errors.Is(err, ErrNotExist) {
		return nil, nil, nil, err
	}
	if unit.Off {
		return nil, nil, nil, nil
	}
	owner := unit.Owner
	if owner == "" {
		if raw, err := f.Read(ctx, "members.yaml"); err == nil {
			var m struct {
				Admins []string `yaml:"admins"`
			}
			yaml.Unmarshal([]byte(raw), &m)
			if len(m.Admins) > 0 {
				owner = m.Admins[0]
			}
		}
	}
	if owner == "" {
		return nil, nil, nil, nil // nobody to work for
	}
	// Upkeep that cannot be read now is left out, said in the log: the
	// agents and the unit's own routines work all the same.
	repos, err := rf.Repos(ctx)
	if err != nil {
		log.Printf("upkeep: %s: cannot list its repos: %v", rf.Unit(), err)
		return nil, nil, nil, nil
	}
	for _, repo := range repos {
		if repo == "config" || (len(unit.Repos) > 0 && !contains(unit.Repos, repo)) {
			continue
		}
		raw, err := rf.ReadRepo(ctx, repo, UpkeepFile)
		if errors.Is(err, ErrNotExist) {
			continue
		}
		if err != nil {
			log.Printf("upkeep: %s/%s: %v", rf.Unit(), repo, err)
			continue
		}
		u, why := ParseUpkeep([]byte(raw))
		for _, w := range why {
			problems = append(problems, repo+"/"+w)
		}
		if u == nil || len(why) > 0 {
			continue
		}
		for _, r := range u.Routines(rf.Unit(), repo, owner) {
			routines = append(routines, r)
			repoOf[r.Name] = repo
		}
	}
	return routines, repoOf, problems, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
