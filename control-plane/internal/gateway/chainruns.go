package gateway

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/textcut"
)

// The runs of a chain for agents (chain_runs): each run's story, turn by
// turn: which agent did what, how long, with which tools, how far it got,
// and what came of it (the changes it opened, merged or not). The commander
// reads it to see whether a chain routes work well (docs/ideas.md, A
// mixture of agents).

// Runs lists a chain's runs; events.Lazy and events.Postgres have it.
type Runs interface {
	Runs(ctx context.Context, q events.RunQuery) ([]events.Run, error)
}

// MaxRunDays is how far back chain_runs looks at most: traces are kept two
// weeks (events.KeepTraces).
const MaxRunDays = 14

// chainRuns tells the runs of chain over the last days (7 by default), in
// unit or every unit the person sees, newest first, with a summary first.
func (t *Tools) chainRuns(ctx context.Context, p Person, chain, unit string, days int) (string, error) {
	if t.Runs == nil {
		return "", refused{"this installation keeps no traces of agents' turns"}
	}
	if !chainPattern.MatchString(chain) {
		return "", fmt.Errorf("chain %q is not a chain's name, e.g. news-page", chain)
	}
	if unit != "" {
		if err := validOrg(unit); err != nil {
			return "", err
		}
	}
	if days <= 0 {
		days = 7
	}
	if days > MaxRunDays {
		days = MaxRunDays
	}
	v, err := t.Git.Visibility(ctx, p.asker())
	if err != nil {
		return "", err
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	runs, err := t.Runs.Runs(ctx, events.RunQuery{Visibility: v, Chain: chain, Unit: unit, Since: since, Limit: 20})
	if err != nil {
		return "", err
	}
	where := "any unit " + p.asker() + " sees"
	if unit != "" {
		where = unit
	}
	if len(runs) == 0 {
		return fmt.Sprintf("No run of the chain %s in %s in the last %d days.", chain, where, days), nil
	}
	var changes []events.Event
	if t.Feed != nil {
		changes, _ = t.Feed.List(ctx, events.Query{Visibility: v, Unit: unit, Since: since, Limit: events.MaxTimeline,
			Kinds: []string{events.KindPROpened, events.KindPRMerged, events.KindPRClosed, events.KindPipeline, events.KindDeploy}})
	}
	out := runsText(chain, where, days, runs, changes)
	if raw := t.chainFile(ctx, chain); raw != "" {
		out += fmt.Sprintf("\n# The chain's file now, %s in garrison/config (propose_chain starts from it)\n\n```yaml\n%s\n```\n", ChainPath(chain), strings.TrimRight(raw, "\n"))
	}
	return out, nil
}

var chainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// asked is how an asked agent said it got on: the last "Status: ..." line
// of its answer (agentapi's statusAsk).
var asked = regexp.MustCompile(`(?im)^[\s*_>-]*status:?[\s*_]*(done|partial|stuck)\b[\s*_:]*(.*)$`)

// prLink finds the changes a turn's tools opened or touched: the Git
// server's link (<unit>/<repo>/changes/<n>) or the app's (c/<unit>/<repo>/<n>).
var prLink = regexp.MustCompile(`https?://[^\s"'<>)/]+/(?:c/([a-z0-9][a-z0-9._-]*)/([A-Za-z0-9._-]+)|([a-z0-9][a-z0-9._-]*)/([A-Za-z0-9._-]+)/changes)/(\d+)\b`)

// turnOf is what runsText says of one turn.
type turnOf struct {
	events.Trace
	depth   int
	took    time.Duration
	tools   map[string]int
	failed  int    // tool calls that failed
	said    string // its last message: the answer
	outcome string // done, partial, stuck: an asked agent's own word
	why     string
}

func readTurn(t events.Trace) turnOf {
	o := turnOf{Trace: t, took: t.Updated.Sub(t.At).Round(time.Second), tools: map[string]int{}}
	for _, s := range t.Steps {
		switch s.Kind {
		case events.StepTool:
			o.tools[s.Tool]++
		case events.StepResult:
			if s.Error {
				o.failed++
			}
		case events.StepSays:
			if strings.TrimSpace(s.Text) != "" {
				o.said = s.Text
			}
		}
	}
	if m := asked.FindAllStringSubmatch(o.said, -1); len(m) > 0 {
		last := m[len(m)-1]
		o.outcome, o.why = strings.ToLower(last[1]), strings.TrimSpace(strings.Trim(last[2], "*_ "))
	}
	return o
}

// pr is a pull request a run opened, by unit/repo#n.
type pr struct{ unit, repo, n string }

func (p pr) String() string { return p.unit + "/" + p.repo + "#" + p.n }

// runsText is the runs' story: a summary per agent, then each run.
func runsText(chain, where string, days int, runs []events.Run, changes []events.Event) string {
	var b strings.Builder
	type agentSum struct {
		turns, failed  int
		took           time.Duration
		calls          int
		done, partial  int
		stuck, unknown int
		tokens         events.Tokens
		models         []string
	}
	sums := map[string]*agentSum{}
	var order []string
	okRuns, failedRuns := 0, 0
	var total time.Duration
	var allTokens events.Tokens
	var stories strings.Builder
	for i, r := range runs {
		turns := make([]turnOf, len(r.Turns))
		depth := map[int64]int{}
		failed := false
		var end time.Time
		var runTokens events.Tokens
		for j, t := range r.Turns {
			turns[j] = readTurn(t)
			if d, ok := depth[t.Parent]; ok && j > 0 {
				turns[j].depth = d + 1
			}
			depth[t.ID] = turns[j].depth
			if t.Status == events.StatusFailed {
				failed = true
			}
			if t.Updated.After(end) {
				end = t.Updated
			}
			name := agentName(t.Agent)
			s := sums[name]
			if s == nil {
				s = &agentSum{}
				sums[name] = s
				order = append(order, name)
			}
			s.turns++
			s.took += turns[j].took
			s.calls += t.Calls
			s.tokens.Add(t.Tokens)
			runTokens.Add(t.Tokens)
			if t.Model != "" && !slices.Contains(s.models, t.Model) {
				s.models = append(s.models, t.Model)
			}
			if t.Status == events.StatusFailed {
				s.failed++
			}
			if j > 0 && turns[j].depth > 0 && t.StartedBy != "" && strings.HasPrefix(t.StartedBy, "agent ") {
				switch turns[j].outcome {
				case "done":
					s.done++
				case "partial":
					s.partial++
				case "stuck":
					s.stuck++
				default:
					s.unknown++
				}
			}
		}
		first := r.Turns[0]
		took := end.Sub(first.At).Round(time.Second)
		total += took
		allTokens.Add(runTokens)
		status := "ok"
		switch {
		case failed:
			status, failedRuns = "failed", failedRuns+1
		case anyRunning(r.Turns):
			status = "running"
		default:
			okRuns++
		}
		fmt.Fprintf(&stories, "\n## Run %d: %s UTC in %s, for %s, %s, %s", i+1, first.At.UTC().Format("2006-01-02 15:04"), first.Unit, first.Person, took, status)
		if runTokens != (events.Tokens{}) {
			fmt.Fprintf(&stories, ", %s", tokensText(runTokens))
		}
		stories.WriteString("\n")
		fmt.Fprintf(&stories, "Started by %s. Task: %s\n", first.StartedBy, clipText(oneLine(first.Task), 300))
		prs := map[pr]bool{}
		var prOrder []pr
		for _, o := range turns {
			indent := strings.Repeat("  ", o.depth)
			role := "first"
			switch {
			case o.ID == first.ID:
			case strings.HasPrefix(o.StartedBy, "agent "):
				role = "asked by " + agentName(strings.TrimPrefix(o.StartedBy, "agent "))
			default:
				role = "went on after a person's answer"
			}
			fmt.Fprintf(&stories, "%s- %s (%s), after %s: %s, %s, %d tool calls", indent, agentName(o.Agent), role,
				o.At.Sub(first.At).Round(time.Second), o.took, o.Status, o.Calls)
			if len(o.tools) > 0 {
				fmt.Fprintf(&stories, " (%s)", toolCounts(o.tools))
			}
			if o.Tokens != (events.Tokens{}) {
				fmt.Fprintf(&stories, ", %s", tokensText(o.Tokens))
			}
			if o.Model != "" {
				fmt.Fprintf(&stories, " on %s", o.Model)
			}
			if o.failed > 0 {
				fmt.Fprintf(&stories, ", %d failed", o.failed)
			}
			if o.outcome != "" {
				fmt.Fprintf(&stories, "; it says: %s", o.outcome)
				if o.why != "" {
					fmt.Fprintf(&stories, ": %s", clipText(o.why, 200))
				}
			}
			stories.WriteString("\n")
			if o.said != "" {
				fmt.Fprintf(&stories, "%s  answer: %s\n", indent, clipText(oneLine(o.said), 400))
			}
			for _, s := range o.Steps {
				if s.Kind != events.StepResult && s.Kind != events.StepSays {
					continue
				}
				for _, m := range prLink.FindAllStringSubmatch(s.Text, -1) {
					p := pr{m[1] + m[3], m[2] + m[4], m[5]}
					if !prs[p] {
						prs[p] = true
						prOrder = append(prOrder, p)
					}
				}
			}
		}
		if len(prOrder) == 0 {
			stories.WriteString("Changes: none opened.\n")
		}
		for _, p := range prOrder {
			fmt.Fprintf(&stories, "Change %s: %s\n", p, whatBecameOf(p, changes))
		}
	}
	n := len(runs)
	fmt.Fprintf(&b, "# The chain %s in %s, the last %d days: %d run(s), %d ok, %d failed", chain, where, days, n, okRuns, failedRuns)
	if n > 0 {
		fmt.Fprintf(&b, ", %s on average", (total / time.Duration(n)).Round(time.Second))
		if allTokens != (events.Tokens{}) {
			fmt.Fprintf(&b, ", %s a run", tokensText(events.Tokens{In: allTokens.In / n, Out: allTokens.Out / n}))
		}
	}
	b.WriteString("\n\nPer agent (turns, time on average, tool calls on average, failed; tokens a turn and its share of the chain's, its models; when asked: how far it said it got):\n")
	sort.SliceStable(order, func(i, j int) bool { return sums[order[i]].turns > sums[order[j]].turns })
	for _, name := range order {
		s := sums[name]
		fmt.Fprintf(&b, "- %s: %d turn(s), %s, %d calls, %d failed", name, s.turns,
			(s.took / time.Duration(s.turns)).Round(time.Second), s.calls/s.turns, s.failed)
		if s.tokens != (events.Tokens{}) {
			fmt.Fprintf(&b, "; %s a turn, %d%% of the chain's", tokensText(events.Tokens{In: s.tokens.In / s.turns, Out: s.tokens.Out / s.turns}),
				100*(s.tokens.In+s.tokens.Out)/max(1, allTokens.In+allTokens.Out))
		}
		if len(s.models) > 0 {
			fmt.Fprintf(&b, "; on %s", strings.Join(s.models, ", "))
		}
		if asked := s.done + s.partial + s.stuck + s.unknown; asked > 0 {
			fmt.Fprintf(&b, "; asked %d time(s): %d done, %d partial, %d stuck", asked, s.done, s.partial, s.stuck)
			if s.unknown > 0 {
				fmt.Fprintf(&b, ", %d without a status", s.unknown)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString(stories.String())
	return b.String()
}

// tokensText says how many tokens t is: "12.3k tokens (12k in, 300 out)".
func tokensText(t events.Tokens) string {
	return fmt.Sprintf("%s tokens (%s in, %s out)", kilo(t.In+t.Out), kilo(t.In), kilo(t.Out))
}

// kilo writes n short: 950, 12.3k, 1.2M.
func kilo(n int) string {
	switch {
	case n >= 1e6:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 1e3:
		return strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}

// whatBecameOf says what became of a pull request, by the feed: merged (by
// whom), closed, or still open, and its build and deploy after a merge.
func whatBecameOf(p pr, changes []events.Event) string {
	n, _ := strconv.Atoi(p.n)
	state, commit := "opened, still open", ""
	// changes are newest first: the oldest word on it is last.
	for i := len(changes) - 1; i >= 0; i-- {
		e := changes[i]
		if e.Unit != p.unit || e.Repo != p.repo || e.PR != n {
			continue
		}
		switch e.Kind {
		case events.KindPRMerged:
			state, commit = "merged", e.Commit
			if e.Actor != "" {
				state += " by " + e.Actor
			}
		case events.KindPRClosed:
			state = "closed without a merge"
		}
	}
	if commit == "" {
		return state
	}
	for _, kind := range []string{events.KindPipeline, events.KindDeploy} {
		for _, e := range changes { // the newest of the merge's
			if e.Kind == kind && e.Unit == p.unit && e.Repo == p.repo && sameCommit(e.Commit, commit) {
				state += fmt.Sprintf("; its %s %s", kind, e.Status)
				break
			}
		}
	}
	return state
}

// sameCommit tells whether two commits, either maybe shortened, are one.
func sameCommit(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

func anyRunning(ts []events.Trace) bool {
	for _, t := range ts {
		if t.Status == events.StatusRunning {
			return true
		}
	}
	return false
}

// agentName is an agent's name without its unit: todo/coder is coder.
func agentName(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[i+1:]
	}
	return id
}

func toolCounts(m map[string]int) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if m[names[i]] != m[names[j]] {
			return m[names[i]] > m[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n
		if m[n] > 1 {
			parts[i] += fmt.Sprintf(" ×%d", m[n])
		}
	}
	return strings.Join(parts, ", ")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// clipText cuts s to n bytes, on a rune.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return textcut.To(s, n) + " …"
}
