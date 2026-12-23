package agents

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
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

// UpkeepFile is the file in a unit's config.
const UpkeepFile = "upkeep.yaml"

// RepoDir holds Garrison's own files in an app's repo, as .github holds
// GitHub's: what is Garrison's stays apart from the project's own files,
// which matters most for a project published elsewhere.
const RepoDir = ".garrison"

// RepoUpkeepFile is a repo's upkeep, in RepoDir. Repos made before it
// have it at the top (LegacyRepoUpkeepFile), which is read when RepoDir
// has none.
const (
	RepoUpkeepFile       = RepoDir + "/upkeep.yaml"
	LegacyRepoUpkeepFile = "upkeep.yaml"
)

// ReadRepoUpkeep reads a repo's upkeep with read (a file of the repo,
// ErrNotExist or "" when missing): RepoUpkeepFile, else the legacy one.
// It returns the content and the path it came from; "" when there is none.
func ReadRepoUpkeep(read func(path string) (string, error)) (raw, path string, err error) {
	for _, p := range []string{RepoUpkeepFile, LegacyRepoUpkeepFile} {
		raw, err := read(p)
		if errors.Is(err, ErrNotExist) || (err == nil && raw == "") {
			continue
		}
		if err != nil {
			return "", p, err
		}
		return raw, p, nil
	}
	return "", "", nil
}

// StaleAlert is the alert the deployer's freshness raises (garrison's
// prometheus rules); a task with on_stale starts on it.
const StaleAlert = "UpkeepStale"

// Upkeep is a repo's upkeep.yaml.
type Upkeep struct {
	Fresh   []Fresh        `yaml:"fresh"`
	Tasks   []UpkeepTask   `yaml:"tasks"`
	Updates *Updates       `yaml:"updates"`
	Tell    []UpkeepNotice `yaml:"tell,omitempty"` // not yet used: publishes.yaml says it today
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

// Updates turns on updates of what the repo is built from: its base
// images (Dockerfile FROM) and its packages (go.mod, pyproject.toml and its
// lock, package.json, requirements.txt, Cargo.toml...). The chain
// dependency-updates proposes them as pull requests, every Every (or on
// Schedule), only of releases at least MinAge old, so that a release
// pulled again or found bad in its first days never lands. Merge says what
// happens to them: review (a person merges, the default), ask (its owner
// is asked first) or auto (merged once the repo's pipeline passed on it,
// where the unit's human in the loop lets its agents merge).
type Updates struct {
	Every    string   `yaml:"every"`
	Schedule string   `yaml:"schedule"`
	Merge    string   `yaml:"merge"`
	MinAge   string   `yaml:"min_age"`
	Files    []string `yaml:"files"` // only these; all it finds if empty
	Do       string   `yaml:"do"`    // more to know, in words: what moves together, what to leave
}

// UpdatesChain is the chain the updates run; UpdatesTask names their routine.
const (
	UpdatesChain   = "dependency-updates"
	UpdatesTask    = "updates"
	DefaultMinAge  = "2w"
	DefaultUpdates = "1w"
)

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
		return nil, []string{RepoUpkeepFile + ": " + err.Error()}
	}
	var why []string
	for i := range u.Fresh {
		f := &u.Fresh[i]
		at := fmt.Sprintf("%s: fresh[%d]", RepoUpkeepFile, i)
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
		at := fmt.Sprintf("%s: tasks[%d]", RepoUpkeepFile, i)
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
	if up := u.Updates; up != nil {
		at := RepoUpkeepFile + ": updates"
		if seen[UpdatesTask] {
			why = append(why, fmt.Sprintf("%s: a task is called %q, as the updates' routine is", at, UpdatesTask))
		}
		if up.Merge != "" && !slices.Contains(MergeModes, up.Merge) {
			why = append(why, fmt.Sprintf("%s: merge is one of %s", at, strings.Join(MergeModes, ", ")))
		}
		if up.Every != "" && up.Schedule != "" {
			why = append(why, at+": every or schedule, not both")
		}
		if up.Every != "" {
			if _, err := ParseDays(up.Every); err != nil {
				why = append(why, at+": every: "+err.Error())
			}
		}
		if up.MinAge != "" {
			if d, err := ParseDays(up.MinAge); err != nil {
				why = append(why, at+": min_age: "+err.Error())
			} else if d < 24*time.Hour {
				why = append(why, at+": min_age must be at least 1d: a release needs days before it is known to be good")
			}
		}
		for i, f := range up.Files {
			if f == "" || strings.HasPrefix(f, "/") || strings.Contains(f, "..") {
				why = append(why, fmt.Sprintf("%s: files[%d] must name a file of the repo, e.g. Dockerfile", at, i))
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
			Task: fmt.Sprintf("Upkeep of %s/%s (its %s): %s", unit, repo, RepoUpkeepFile, strings.TrimSpace(t.Do))}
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
	if up := u.Updates; up != nil {
		r := Routine{Chain: UpdatesChain, Name: "upkeep-" + repo + "-" + UpdatesTask, Owner: owner, Schedule: up.Schedule, Merge: up.Merge,
			Task: up.task(unit, repo)}
		if r.Merge == "" {
			r.Merge = MergeReview
		}
		if up.Schedule == "" {
			every := up.Every
			if every == "" {
				every = DefaultUpdates
			}
			if d, err := ParseDays(every); err == nil {
				r.Raw = d.String()
			} else {
				r.Raw = every
			}
		}
		out = append(out, r)
	}
	return out
}

// task is the updates' instruction for the chain.
func (up *Updates) task(unit, repo string) string {
	age := up.MinAge
	if age == "" {
		age = DefaultMinAge
	}
	files := "every file it is built from that names versions (Dockerfile FROM lines, go.mod, pyproject.toml with its lock, package.json, requirements.txt, Cargo.toml, a pipeline's images)"
	if len(up.Files) > 0 {
		files = "only " + strings.Join(up.Files, ", ")
	}
	if unit == PlatformUnit {
		return up.platformTask(repo, age)
	}
	t := fmt.Sprintf("Dependency updates of %s/%s (its %s, updates): look at %s; propose updates only to releases published at least %s ago (min_age), newest such first."+urgentUpdates, unit, repo, RepoUpkeepFile, files, age)
	if d := strings.TrimSpace(up.Do); d != "" {
		t += " The repo says: " + d
	}
	return t
}

// urgentUpdates lets a mend of what attackers use land at once: waiting for
// others to find a release's faults costs more there than it saves.
const urgentUpdates = " One that mends a vulnerability list_vulnerabilities calls urgent here need not wait for that age: name the vulnerability in the change."

// platformTask is the updates' instruction for a system stack, a repo of
// garrison: other people's software, of which Garrison only names the
// version. It has no pipeline; the gateway checks that a merge by itself
// changes nothing but versions, and the deployer goes back to the one before
// if the new one does not run.
func (up *Updates) platformTask(repo, age string) string {
	t := fmt.Sprintf("Updates of the system stack %s/%s (its %s, updates): look only at the image: lines of its kubernetes.yaml, and change nothing but their tags, each to an exact release of the same image and variant (13.4.2, not 13.4 or latest); propose only releases published at least %s ago (min_age), newest such first."+urgentUpdates+" A new major version, and one whose notes name a breaking change, a migration or a manual step, you only report. All of the repo's images that move go in one pull request.", PlatformUnit, repo, RepoUpkeepFile, age)
	if up.Merge == MergeAuto {
		t += " The repo has no pipeline, so merge_change needs none: call it in this run, right after proposing. The deployer watches the new version and goes back to the one before if it does not run; if the feed says it went back from a version, do not propose that version again."
	}
	if d := strings.TrimSpace(up.Do); d != "" {
		t += " The repo says: " + d
	}
	return t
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

// UnitOwner is implemented by files of a unit without members.yaml, whose
// upkeep is for whom Owner names: garrison's, for its first root admin.
type UnitOwner interface {
	Owner(ctx context.Context) (string, error)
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
	if o, ok := f.(UnitOwner); ok && owner == "" {
		if owner, err = o.Owner(ctx); err != nil {
			log.Printf("upkeep: %s: cannot tell whose it is: %v", rf.Unit(), err)
			return nil, nil, nil, nil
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
		raw, _, err := ReadRepoUpkeep(func(p string) (string, error) { return rf.ReadRepo(ctx, repo, p) })
		if err == nil && raw == "" {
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
