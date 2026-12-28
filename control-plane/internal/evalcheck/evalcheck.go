// Package evalcheck is the check garrison/evals on garrison/config's pull
// requests (docs/ideas.md, "Evals"): a pull request that changes an agent
// (its folder, a skill, the culture, the chains or the models) has the
// cases of the agents it changes run on main's files and on its own, in the
// agent service's sandboxes on the real LLM, with a fake for every tool, and
// gets a comment with each case's runs before and after, and the status
// garrison/evals: success, or warning where a case passed less often. It
// fails the check only where garrison/config's evals.yaml says
// block_on_drop. Runs cost tokens: at most max_turns turns per pull request.
//
// A unit's cases are in its own config repo (evals.yaml, under cases:,
// beside the same settings), written by its people: what its agents must
// get right there. A pull request of the unit's config that changes them,
// or what its agents may do there (grants, routines, autonomy), has them
// run on main's config and on its own, with the unit's agents as each
// would have them and the unit's unit.md as the case's person sees it now,
// and gets the same comment and status. Only the unit's people see them.
// A pull request of garrison/config that changes an agent runs each
// unit's cases of it too, within the unit's own max_turns: its comment
// shows each unit's counts only, and the details go into the unit's feed.
package evalcheck

import (
	"context"
	"fmt"
	"log"
	"path"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/evals"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/hooks"
	"garrison/control-plane/internal/textcut"
)

// Context is the check's commit status context.
const Context = "garrison/evals"

// SettingsFile is garrison/config's file of the check's settings.
const SettingsFile = "evals.yaml"

// Settings are the check's, from SettingsFile on main.
type Settings struct {
	Runs        int  `yaml:"runs"`          // each case's runs, before and after; 3 by default
	MaxTurns    int  `yaml:"max_turns"`     // turns per pull request at most; 50 by default
	BlockOnDrop bool `yaml:"block_on_drop"` // a case that passes less often fails the check
}

func (s Settings) runs() int {
	if s.Runs > 0 {
		return s.Runs
	}
	return 3
}

func (s Settings) maxTurns() int {
	if s.MaxTurns > 0 {
		return s.MaxTurns
	}
	return 50
}

// Git is what the check needs of the Git server (gateway.Git).
type Git interface {
	Units(ctx context.Context, as string) ([]gateway.Unit, error)
	ConfigPulls(ctx context.Context, org string) ([]gateway.ConfigPull, error)
	ConfigFilesAt(ctx context.Context, org, ref string) (map[string]string, error)
	ChangedFiles(ctx context.Context, org, repo, base, head string) ([]string, error)
	CommitStatus(ctx context.Context, org, repo, sha, context string) (string, error)
	SetStatus(ctx context.Context, org, repo, sha, context, state, description string) error
	CommentOn(ctx context.Context, org, repo string, number int, body string) error
}

// UnitMD is unit.md as a person sees it (agentapi.UnitDescriber).
type UnitMD interface {
	UnitMD(ctx context.Context, unit, person string) (string, error)
}

// Checker runs the check on the config repos' open pull requests.
type Checker struct {
	Git   Git
	Turns evals.Turner
	// Units, if set, tell a unit's case without a unit_md the unit as it
	// is; and only then are the units' own pull requests checked.
	Units UnitMD
	// Poster, if set, posts a unit's details of a garrison/config pull
	// request into the unit's feed (agentapi.Poster).
	Poster Poster
	Wake   <-chan struct{} // starts a look before the interval is over
}

// Poster posts into a unit's feed.
type Poster interface {
	Post(ctx context.Context, p gateway.Post) (gateway.Posted, error)
}

// Run looks at the open pull requests every interval, until ctx ends.
func (c *Checker) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := c.Once(ctx); err != nil {
			log.Printf("evals: %v", err)
		}
		if !hooks.Sleep(ctx, interval, c.Wake) {
			return
		}
	}
}

// Once checks each open pull request that changes an agent, or a unit's
// cases, and has no status of the check yet, one after the other.
func (c *Checker) Once(ctx context.Context) error {
	var units []string
	if c.Units != nil {
		list, err := c.Git.Units(ctx, "")
		if err != nil {
			return err
		}
		for _, u := range list {
			if u.Name != agents.PlatformUnit {
				units = append(units, u.Name)
			}
		}
	}
	orgs := append([]string{agents.PlatformUnit}, units...)
	for _, org := range orgs {
		prs, err := c.Git.ConfigPulls(ctx, org)
		if err != nil {
			log.Printf("evals: %s/config: %v", org, err)
			continue // a unit without a config repo, say
		}
		for _, pr := range prs {
			if state, err := c.Git.CommitStatus(ctx, org, gateway.ConfigRepo, pr.HeadSHA, Context); err != nil {
				return err
			} else if state != "" {
				continue // checked, or being checked
			}
			check := func(ctx context.Context, pr gateway.ConfigPull) error { return c.check(ctx, pr, units) }
			if org != agents.PlatformUnit {
				check = func(ctx context.Context, pr gateway.ConfigPull) error { return c.checkUnit(ctx, org, pr) }
			}
			if err := check(ctx, pr); err != nil {
				log.Printf("evals: %s/config#%d: %v", org, pr.Number, err)
				c.Git.SetStatus(ctx, org, gateway.ConfigRepo, pr.HeadSHA, Context, "error", "the evals could not run: "+err.Error())
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	return nil
}

// check runs the cases of the agents pr of garrison/config changes, before
// and after: their own, and units' of them.
func (c *Checker) check(ctx context.Context, pr gateway.ConfigPull, units []string) error {
	const org = agents.PlatformUnit
	changed, err := c.Git.ChangedFiles(ctx, org, gateway.ConfigRepo, pr.BaseSHA, pr.HeadSHA)
	if err != nil {
		return err
	}
	which, all := Affected(changed)
	if len(which) == 0 && !all {
		return nil // no agent changes: nothing to check
	}
	after, err := c.Git.ConfigFilesAt(ctx, org, pr.HeadSHA)
	if err != nil {
		return err
	}
	before, err := c.Git.ConfigFilesAt(ctx, org, pr.BaseSHA)
	if err != nil {
		return err
	}
	set, err := settings(before[SettingsFile])
	if err != nil {
		return err
	}
	cases, err := evals.Cases(after, "")
	if err != nil {
		return err
	}
	if !all {
		cases = slices.DeleteFunc(cases, func(k evals.Case) bool { return !slices.Contains(which, name(k.Agent)) })
	}
	was, is := evals.For(c.Turns, before, agents.Sampling{}), evals.For(c.Turns, after, agents.Sampling{})
	var byUnit []UnitRow
	for _, unit := range units {
		r, err := c.unitCases(ctx, unit, pr, before, after, which, all)
		if err != nil {
			log.Printf("evals: garrison/config#%d: %s's cases: %v", pr.Number, unit, err)
			continue // the unit's cases are its own to fix
		}
		if r != nil {
			byUnit = append(byUnit, *r)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return c.run(ctx, org, pr, set, cases, func(k evals.Case) *evals.Runner {
		if hasAgent(before, k.Agent) {
			return was
		}
		return nil // new: nothing to compare with
	}, is, "each case of the agents this changes", byUnit)
}

// UnitRow is a unit's cases of the agents a pull request of
// garrison/config changes: how many of their runs passed, before and
// after. The runs themselves go into the unit's feed.
type UnitRow struct {
	Unit                  string
	Before, After, OfRuns int // runs passed on main, with the change; of how many each
}

func (r UnitRow) worse() bool { return r.After < r.Before }

// unitCases runs unit's cases of the changed agents (all: every one) with
// garrison/config before and after, the unit's config as on main, and
// posts the details into its feed; nil if it has none.
func (c *Checker) unitCases(ctx context.Context, unit string, pr gateway.ConfigPull, before, after map[string]string, which []string, all bool) (*UnitRow, error) {
	files, err := c.Git.ConfigFilesAt(ctx, unit, "main")
	if err != nil {
		return nil, err
	}
	file, ok := files[evals.UnitFile]
	if !ok {
		return nil, nil
	}
	set, err := settings(file)
	if err != nil {
		return nil, err
	}
	cases, err := evals.ParseUnit([]byte(file), unit)
	if err != nil {
		return nil, err
	}
	if !all {
		cases = slices.DeleteFunc(cases, func(k evals.Case) bool { return !slices.Contains(which, name(k.Agent)) })
	}
	if len(cases) == 0 {
		return nil, nil
	}
	if err := c.tell(ctx, unit, cases); err != nil {
		return nil, err
	}
	cases, runs, left := Budget(cases, set.runs(), set.maxTurns())
	log.Printf("evals: garrison/config#%d: %s: %d cases, %d runs each", pr.Number, unit, len(cases), runs)
	was := evals.For(c.Turns, before, agents.Sampling{}).InUnit(unit, files)
	is := evals.For(c.Turns, after, agents.Sampling{}).InUnit(unit, files)
	out := &UnitRow{Unit: unit, OfRuns: len(cases) * runs}
	var rows []Row
	for _, k := range cases {
		b := was.Run(ctx, k, runs, nil)
		row := Row{Case: k, Before: &b, After: is.Run(ctx, k, runs, nil)}
		out.Before += row.Before.Passed
		out.After += row.After.Passed
		rows = append(rows, row)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if c.Poster != nil {
		text := Comment(rows, runs, left, fmt.Sprintf("%s's own cases of the agents garrison/config#%d (%s) changes", unit, pr.Number, pr.Title))
		if _, err := c.Poster.Post(ctx, gateway.Post{Agent: unit + "/" + name(cases[0].Agent), Text: text}); err != nil {
			log.Printf("evals: garrison/config#%d: %s's feed: %v", pr.Number, unit, err)
		}
	}
	return out, nil
}

// tell gives each of unit's cases without a unit_md the unit's unit.md as
// its person sees it now.
func (c *Checker) tell(ctx context.Context, unit string, cases []evals.Case) error {
	if c.Units == nil {
		return nil
	}
	told := map[string]string{}
	for i, k := range cases {
		if k.UnitMD != "" {
			continue
		}
		md, ok := told[k.Person]
		if !ok {
			var err error
			if md, err = c.Units.UnitMD(ctx, unit, k.Person); err != nil {
				return fmt.Errorf("unit.md of %s as %s: %w", unit, k.Person, err)
			}
			told[k.Person] = md
		}
		cases[i].UnitMD = md
	}
	return nil
}

// UnitAffects tells whether a change of a unit's config files may change
// what its cases find: the cases, or what its agents may do there.
func UnitAffects(files []string) bool {
	return slices.ContainsFunc(files, func(f string) bool {
		return slices.Contains([]string{evals.UnitFile, agents.GrantsFile, agents.RoutinesFile, "autonomy.yaml"}, f)
	})
}

// checkUnit runs the cases of unit when pr of its config changes them, or
// what its agents may do there, before and after.
func (c *Checker) checkUnit(ctx context.Context, unit string, pr gateway.ConfigPull) error {
	changed, err := c.Git.ChangedFiles(ctx, unit, gateway.ConfigRepo, pr.BaseSHA, pr.HeadSHA)
	if err != nil {
		return err
	}
	if !UnitAffects(changed) {
		return nil
	}
	after, err := c.Git.ConfigFilesAt(ctx, unit, pr.HeadSHA)
	if err != nil {
		return err
	}
	if _, ok := after[evals.UnitFile]; !ok {
		return nil // the unit has no cases
	}
	before, err := c.Git.ConfigFilesAt(ctx, unit, pr.BaseSHA)
	if err != nil {
		return err
	}
	platform, err := c.Git.ConfigFilesAt(ctx, agents.PlatformUnit, "main")
	if err != nil {
		return err
	}
	set, err := settings(before[evals.UnitFile])
	if err != nil {
		return err
	}
	cases, err := evals.ParseUnit([]byte(after[evals.UnitFile]), unit)
	if err != nil {
		return fmt.Errorf("%s: %w", evals.UnitFile, err)
	}
	// What the agent is told of the unit: as the case's person sees it now.
	if err := c.tell(ctx, unit, cases); err != nil {
		return err
	}
	is := evals.For(c.Turns, platform, agents.Sampling{}).InUnit(unit, after)
	was := evals.For(c.Turns, platform, agents.Sampling{}).InUnit(unit, before)
	// Only the cases changed: main's config is this one, so runs before
	// would only say the same again.
	onlyCases := !slices.ContainsFunc(changed, func(f string) bool { return f != evals.UnitFile })
	return c.run(ctx, unit, pr, set, cases, func(evals.Case) *evals.Runner {
		if onlyCases {
			return nil
		}
		return was
	}, is, "each case of "+unit+"'s "+evals.UnitFile, nil)
}

// run runs cases, after with is and before with what before gives (nil:
// not before), comments on pr of org's config, with units' counts, and
// sets its status.
func (c *Checker) run(ctx context.Context, org string, pr gateway.ConfigPull, set Settings, cases []evals.Case, before func(evals.Case) *evals.Runner, is *evals.Runner, what string, units []UnitRow) error {
	if len(cases)+len(units) == 0 {
		return c.Git.SetStatus(ctx, org, gateway.ConfigRepo, pr.HeadSHA, Context, "success", "no cases for what it changes")
	}
	cases, runs, left := Budget(cases, set.runs(), set.maxTurns())
	if err := c.Git.SetStatus(ctx, org, gateway.ConfigRepo, pr.HeadSHA, Context, "pending",
		fmt.Sprintf("running %d cases, %d times each, before and after", len(cases), runs)); err != nil {
		return err
	}
	log.Printf("evals: %s/config#%d: %d cases, %d runs each", org, pr.Number, len(cases), runs)
	var rows []Row
	for _, k := range cases {
		row := Row{Case: k, After: is.Run(ctx, k, runs, nil)}
		if was := before(k); was != nil {
			b := was.Run(ctx, k, runs, nil)
			row.Before = &b
		}
		rows = append(rows, row)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	state, desc := Verdict(rows, set.BlockOnDrop, units...)
	comment := Comment(rows, runs, left, what) + UnitsComment(units)
	if err := c.Git.CommentOn(ctx, org, gateway.ConfigRepo, pr.Number, comment); err != nil {
		return err
	}
	return c.Git.SetStatus(ctx, org, gateway.ConfigRepo, pr.HeadSHA, Context, state, desc)
}

// settings reads the check's settings from an evals.yaml; none: defaults.
func settings(file string) (Settings, error) {
	var set Settings
	if file == "" {
		return set, nil
	}
	if err := yaml.Unmarshal([]byte(file), &set); err != nil {
		return set, fmt.Errorf("%s: %w", SettingsFile, err)
	}
	return set, nil
}

// Affected are the agents changed files touch, by name; all is true when a
// change touches every agent (its culture and conventions, the shared skills, the chains,
// the models), so every case runs.
func Affected(files []string) (names []string, all bool) {
	for _, f := range files {
		switch {
		case strings.HasPrefix(f, agents.Dir+"/"):
			n := strings.SplitN(strings.TrimPrefix(f, agents.Dir+"/"), "/", 2)[0]
			if n != "" && strings.Contains(strings.TrimPrefix(f, agents.Dir+"/"), "/") && !slices.Contains(names, n) {
				names = append(names, n)
			} else if !strings.Contains(strings.TrimPrefix(f, agents.Dir+"/"), "/") {
				all = true // a file of agents/ itself: the culture, say
			}
		case strings.HasPrefix(f, "blueprints/"):
			for _, n := range []string{agents.CommanderName, agents.OperatorName} {
				if !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		case f == agents.CultureFile, f == agents.ConventionsFile, strings.HasPrefix(f, "skills/"), strings.HasPrefix(f, "chains/"), strings.HasPrefix(f, "llm/"):
			all = true
		}
	}
	return names, all
}

// Budget keeps the runs of cases within maxTurns, before and after: fewer
// runs each, down to one, then fewer cases; left is how many were left out.
func Budget(cases []evals.Case, runs, maxTurns int) ([]evals.Case, int, int) {
	for runs > 1 && len(cases)*runs*2 > maxTurns {
		runs--
	}
	if fit := max(maxTurns/2, 1); len(cases) > fit {
		return cases[:fit], 1, len(cases) - fit
	}
	return cases, runs, 0
}

// Row is a case's runs before and after; Before is nil for an agent the
// pull request adds.
type Row struct {
	Case   evals.Case
	Before *evals.Result
	After  evals.Result
}

// worse tells whether the case passed less often after.
func (r Row) worse() bool { return r.Before != nil && r.After.Passed < r.Before.Passed }

// Verdict is the check's state and description: of its cases, and of
// units' whose runs passed less often.
func Verdict(rows []Row, block bool, units ...UnitRow) (state, desc string) {
	n := 0
	for _, r := range rows {
		if r.worse() {
			n++
		}
	}
	u := 0
	for _, r := range units {
		if r.worse() {
			u++
		}
	}
	if n+u == 0 {
		desc = fmt.Sprintf("%d cases, none passed less often", len(rows))
		if len(units) > 0 {
			desc = fmt.Sprintf("%d cases and %d units' own, none passed less often", len(rows), len(units))
		}
		return "success", desc
	}
	desc = fmt.Sprintf("%d of %d cases passed less often: see the comment", n, len(rows))
	if u > 0 {
		desc = fmt.Sprintf("%d of %d cases, and the cases of %d of %d units, passed less often: see the comment", n, len(rows), u, len(units))
	}
	if block {
		return "failure", desc
	}
	return "warning", desc
}

// Comment is the table of the runs, for the pull request; what says which
// cases they are. A unit's case not run before (only the cases changed)
// shows "—".
func Comment(rows []Row, runs, left int, what string) string {
	var b strings.Builder
	if len(rows) == 0 {
		fmt.Fprintf(&b, "**Evals** (%s): no case of its own for what this changes.\n", Context)
		return b.String()
	}
	fmt.Fprintf(&b, "**Evals** (%s): %s, %d times on main and %d times with this change, on the real LLM with a fake for every tool.\n\n", Context, what, runs, runs)
	b.WriteString("| Agent | Case | main | this change |\n| --- | --- | --- | --- |\n")
	for _, r := range rows {
		before := "new"
		if r.Before == nil && r.Case.Unit != "" {
			before = "—" // only the cases changed
		}
		if r.Before != nil {
			before = fmt.Sprintf("%d/%d", r.Before.Passed, len(r.Before.Runs))
		}
		after := fmt.Sprintf("%d/%d", r.After.Passed, len(r.After.Runs))
		if r.worse() {
			after += " ← worse"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", name(r.Case.Agent), strings.ReplaceAll(r.Case.Name, "|", "/"), before, after)
	}
	var misses []string
	for _, r := range rows {
		seen := map[string]bool{}
		for _, run := range r.After.Runs {
			for _, m := range run.Misses {
				if !seen[m] {
					seen[m] = true
					misses = append(misses, fmt.Sprintf("- %s, %s: %s", name(r.Case.Agent), r.Case.Name, shorten(m, 200)))
				}
			}
		}
	}
	if len(misses) > 0 {
		b.WriteString("\nWhat did not hold with this change:\n" + strings.Join(misses, "\n") + "\n")
	}
	if left > 0 {
		fmt.Fprintf(&b, "\n%d more cases were left out: max_turns in %s allows no more.\n", left, SettingsFile)
	}
	return b.String()
}

// UnitsComment is each unit's counts, for garrison/config's pull request:
// the cases themselves may name what is private to the unit, so their
// details go to its feed only.
func UnitsComment(units []UnitRow) string {
	if len(units) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nUnits' own cases of these agents (runs passed; the details are in each unit's feed, for its people):\n\n| Unit | main | this change |\n| --- | --- | --- |\n")
	for _, r := range units {
		after := fmt.Sprintf("%d/%d", r.After, r.OfRuns)
		if r.worse() {
			after += " ← worse"
		}
		fmt.Fprintf(&b, "| %s | %d/%d | %s |\n", r.Unit, r.Before, r.OfRuns, after)
	}
	return b.String()
}

// name is an agent's name from a case's agent (commander, todo/coder).
func name(agent string) string { return path.Base(agent) }

// hasAgent tells whether files define the agent.
func hasAgent(files map[string]string, agent string) bool {
	_, ok := files[agents.Dir+"/"+name(agent)+"/agent.yaml"]
	return ok
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return textcut.To(s, n) + "…"
	}
	return s
}
