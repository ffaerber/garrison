// Package evalcheck is the check garrison/evals on garrison/config's pull
// requests (docs/ideas.md, "Evals"): a pull request that changes an agent
// (its folder, a skill, the culture, the chains or the models) has the
// cases of the agents it changes run on main's files and on its own, in the
// agent service's sandboxes on the real LLM, with a fake for every tool, and
// gets a comment with each case's runs before and after, and the status
// garrison/evals: success, or warning where a case passed less often. It
// fails the check only where garrison/config's evals.yaml says
// block_on_drop. Runs cost tokens: at most max_turns turns per pull request.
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

// Gitea is what the check needs of it (gateway.Gitea).
type Gitea interface {
	ConfigPulls(ctx context.Context) ([]gateway.ConfigPull, error)
	ConfigFilesAt(ctx context.Context, ref string) (map[string]string, error)
	ChangedFiles(ctx context.Context, org, repo, base, head string) ([]string, error)
	CommitStatus(ctx context.Context, org, repo, sha, context string) (string, error)
	SetStatus(ctx context.Context, org, repo, sha, context, state, description string) error
	CommentOn(ctx context.Context, org, repo string, number int, body string) error
}

// Checker runs the check on garrison/config's open pull requests.
type Checker struct {
	Gitea Gitea
	Turns evals.Turner
	Wake  <-chan struct{} // starts a look before the interval is over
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

// Once checks each open pull request that changes an agent and has no
// status of the check yet, one after the other.
func (c *Checker) Once(ctx context.Context) error {
	prs, err := c.Gitea.ConfigPulls(ctx)
	if err != nil {
		return err
	}
	for _, pr := range prs {
		if state, err := c.Gitea.CommitStatus(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.HeadSHA, Context); err != nil {
			return err
		} else if state != "" {
			continue // checked, or being checked
		}
		if err := c.check(ctx, pr); err != nil {
			log.Printf("evals: garrison/config#%d: %v", pr.Number, err)
			c.Gitea.SetStatus(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.HeadSHA, Context, "error", "the evals could not run: "+err.Error())
		}
	}
	return nil
}

// check runs the cases of the agents pr changes, before and after.
func (c *Checker) check(ctx context.Context, pr gateway.ConfigPull) error {
	changed, err := c.Gitea.ChangedFiles(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.BaseSHA, pr.HeadSHA)
	if err != nil {
		return err
	}
	which, all := Affected(changed)
	if len(which) == 0 && !all {
		return nil // no agent changes: nothing to check
	}
	after, err := c.Gitea.ConfigFilesAt(ctx, pr.HeadSHA)
	if err != nil {
		return err
	}
	before, err := c.Gitea.ConfigFilesAt(ctx, pr.BaseSHA)
	if err != nil {
		return err
	}
	var set Settings
	if s, ok := before[SettingsFile]; ok {
		if err := yaml.Unmarshal([]byte(s), &set); err != nil {
			return fmt.Errorf("%s: %w", SettingsFile, err)
		}
	}
	cases, err := evals.Cases(after, "")
	if err != nil {
		return err
	}
	if !all {
		cases = slices.DeleteFunc(cases, func(k evals.Case) bool { return !slices.Contains(which, name(k.Agent)) })
	}
	if len(cases) == 0 {
		return c.Gitea.SetStatus(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.HeadSHA, Context, "success", "no cases for the agents it changes")
	}
	cases, runs, left := Budget(cases, set.runs(), set.maxTurns())
	if err := c.Gitea.SetStatus(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.HeadSHA, Context, "pending",
		fmt.Sprintf("running %d cases, %d times each, before and after", len(cases), runs)); err != nil {
		return err
	}
	log.Printf("evals: garrison/config#%d: %d cases, %d runs each", pr.Number, len(cases), runs)
	was, is := evals.For(c.Turns, before, agents.Sampling{}), evals.For(c.Turns, after, agents.Sampling{})
	var rows []Row
	for _, k := range cases {
		row := Row{Case: k, After: is.Run(ctx, k, runs, nil)}
		if hasAgent(before, k.Agent) {
			b := was.Run(ctx, k, runs, nil)
			row.Before = &b
		}
		rows = append(rows, row)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	state, desc := Verdict(rows, set.BlockOnDrop)
	if err := c.Gitea.CommentOn(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.Number, Comment(rows, runs, left)); err != nil {
		return err
	}
	return c.Gitea.SetStatus(ctx, agents.PlatformUnit, gateway.ConfigRepo, pr.HeadSHA, Context, state, desc)
}

// Affected are the agents changed files touch, by name; all is true when a
// change touches every agent (its culture, the shared skills, the chains,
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
		case f == agents.CultureFile, strings.HasPrefix(f, "skills/"), strings.HasPrefix(f, "chains/"), strings.HasPrefix(f, "llm/"):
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

// Verdict is the check's state and description.
func Verdict(rows []Row, block bool) (state, desc string) {
	n := 0
	for _, r := range rows {
		if r.worse() {
			n++
		}
	}
	if n == 0 {
		return "success", fmt.Sprintf("%d cases, none passed less often", len(rows))
	}
	desc = fmt.Sprintf("%d of %d cases passed less often: see the comment", n, len(rows))
	if block {
		return "failure", desc
	}
	return "warning", desc
}

// Comment is the table of the runs, for the pull request.
func Comment(rows []Row, runs, left int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Evals** (%s): each case of the agents this changes, %d times on main and %d times with this change, on the real LLM with a fake for every tool.\n\n", Context, runs, runs)
	b.WriteString("| Agent | Case | main | this change |\n| --- | --- | --- | --- |\n")
	for _, r := range rows {
		before := "new"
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
		return s[:n] + "…"
	}
	return s
}
