package evalcheck

import (
	"context"
	"strings"
	"sync"
	"testing"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/evals"
	"garrison/control-plane/internal/gateway"
)

func TestAffected(t *testing.T) {
	names, all := Affected([]string{"agents/commander/prompt.md", "agents/commander/evals.yaml", "agents/coder/skills/x/SKILL.md", "README.md"})
	if all || strings.Join(names, ",") != "commander,coder" {
		t.Errorf("names %v all %v", names, all)
	}
	for _, f := range []string{"culture.md", "conventions.md", "llm/models.yaml", "skills/build/SKILL.md", "chains/news-page.yaml"} {
		if _, all := Affected([]string{f}); !all {
			t.Errorf("%s: not every agent", f)
		}
	}
	if names, all := Affected([]string{"blueprints/media/blueprint.yaml", "agents/operator/prompt.md"}); all || strings.Join(names, ",") != "commander,operator" {
		t.Errorf("a blueprint: %v %v", names, all)
	}
	if names, all := Affected([]string{"README.md", "evals.yaml"}); len(names) > 0 || all {
		t.Errorf("no agent: %v %v", names, all)
	}
}

func TestBudget(t *testing.T) {
	cases := make([]evals.Case, 10)
	if got, runs, left := Budget(cases, 3, 50); len(got) != 10 || runs != 2 || left != 0 {
		t.Errorf("10 cases in 50 turns: %d cases, %d runs, %d left", len(got), runs, left)
	}
	if got, runs, left := Budget(make([]evals.Case, 40), 3, 50); len(got) != 25 || runs != 1 || left != 15 {
		t.Errorf("40 cases in 50 turns: %d cases, %d runs, %d left", len(got), runs, left)
	}
}

// fakeGit, a fake of the Git server, is garrison/config with one change.
type fakeGit struct {
	mu       sync.Mutex
	before   map[string]string
	after    map[string]string
	changed  []string
	statuses []string // state: description
	comments []string
}

func (g *fakeGit) Units(context.Context, string) ([]gateway.Unit, error) { return nil, nil }
func (g *fakeGit) ConfigPulls(context.Context, string) ([]gateway.ConfigPull, error) {
	return []gateway.ConfigPull{{Number: 7, HeadSHA: "head", BaseSHA: "base", BaseRef: "main"}}, nil
}
func (g *fakeGit) ConfigFilesAt(_ context.Context, _, ref string) (map[string]string, error) {
	if ref == "head" {
		return g.after, nil
	}
	return g.before, nil
}
func (g *fakeGit) ChangedFiles(context.Context, string, string, string, string) ([]string, error) {
	return g.changed, nil
}
func (g *fakeGit) CommitStatus(context.Context, string, string, string, string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.statuses) == 0 {
		return "", nil
	}
	return "set", nil
}
func (g *fakeGit) SetStatus(_ context.Context, _, _, _, _, state, desc string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.statuses = append(g.statuses, state+": "+desc)
	return nil
}
func (g *fakeGit) CommentOn(_ context.Context, _, _ string, _ int, body string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.comments = append(g.comments, body)
	return nil
}

// turns answer as the agent's prompt says: "ask back" makes it ask which
// app, anything else hands the work to the coder.
type turns struct{}

func (turns) EvalTurn(ctx context.Context, e agentapi.EvalRun, _ gateway.Person, _ []agentapi.Message, _ string) (agentapi.SaidInApp, error) {
	if strings.Contains(e.Agent.Prompt, "ask back") {
		return agentapi.SaidInApp{Answer: "Which one: app or quotes?"}, nil
	}
	e.Fake.Call(ctx, e.Agent.ID(), "ask_agent", []byte(`{"agent":"todo/coder","task":"make it blue"}`))
	return agentapi.SaidInApp{Answer: "The coder is on it."}, nil
}

func files(prompt string) map[string]string {
	return map[string]string{
		"agents/commander/agent.yaml": "description: Commands\ntools: [suggest]\n",
		"agents/commander/prompt.md":  prompt,
		"agents/commander/evals.yaml": `
- name: asks which app
  say: In todo, make the background blue.
  expect:
    not: [ask_agent]
    answer: quotes
`,
	}
}

// TestACheckSaysWhatAChangeDoes: a pull request that changes the
// commander's prompt gets each of its cases run before and after, a comment
// with the table, and a warning where a case passed less often.
func TestACheckSaysWhatAChangeDoes(t *testing.T) {
	g := &fakeGit{before: files("Always ask back when unclear."), after: files("Hand work over at once."),
		changed: []string{"agents/commander/prompt.md"}}
	c := &Checker{Git: g, Turns: turns{}}
	if err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(g.statuses) != 2 || !strings.HasPrefix(g.statuses[0], "pending: running 1 cases, 3 times each") ||
		g.statuses[1] != "warning: 1 of 1 cases passed less often: see the comment" {
		t.Errorf("statuses %q", g.statuses)
	}
	if len(g.comments) != 1 || !strings.Contains(g.comments[0], "| commander | asks which app | 3/3 | 0/3 ← worse |") ||
		!strings.Contains(g.comments[0], "calls ask_agent") {
		t.Errorf("comment %q", g.comments)
	}
	// Checked once: the next look leaves it be.
	if err := c.Once(context.Background()); err != nil || len(g.statuses) != 2 {
		t.Errorf("again: %v %q", err, g.statuses)
	}
	// It may fail the check, where evals.yaml says so.
	g = &fakeGit{before: files("Always ask back when unclear."), after: files("Hand work over at once."),
		changed: []string{"agents/commander/prompt.md"}}
	g.before[SettingsFile] = "block_on_drop: true\nruns: 1\n"
	(&Checker{Git: g, Turns: turns{}}).Once(context.Background())
	if len(g.statuses) != 2 || !strings.HasPrefix(g.statuses[1], "failure:") || !strings.Contains(g.statuses[0], "1 times each") {
		t.Errorf("blocking: %q", g.statuses)
	}
	// A change of no agent is left alone.
	g = &fakeGit{before: files("x"), after: files("x"), changed: []string{"README.md"}}
	(&Checker{Git: g, Turns: turns{}}).Once(context.Background())
	if len(g.statuses)+len(g.comments) != 0 {
		t.Errorf("no agent changed: %q %q", g.statuses, g.comments)
	}
	_ = agents.Dir
}

// units is garrison/config and the unit todo's config, with one pull
// request of todo's.
type units struct {
	fakeGit
	platform map[string]string
	unitMDs  []string // who it was read as
}

func (u *units) Units(context.Context, string) ([]gateway.Unit, error) {
	return []gateway.Unit{{Name: "garrison"}, {Name: "todo"}}, nil
}
func (u *units) ConfigPulls(_ context.Context, org string) ([]gateway.ConfigPull, error) {
	if org != "todo" {
		return nil, nil
	}
	return []gateway.ConfigPull{{Number: 3, HeadSHA: "head", BaseSHA: "base", BaseRef: "main"}}, nil
}
func (u *units) ConfigFilesAt(_ context.Context, org, ref string) (map[string]string, error) {
	if org == "garrison" {
		return u.platform, nil
	}
	return u.fakeGit.ConfigFilesAt(context.Background(), org, ref)
}
func (u *units) UnitMD(_ context.Context, unit, person string) (string, error) {
	u.unitMDs = append(u.unitMDs, unit+" as "+person)
	return "# " + unit, nil
}

// granted: an agent with a grant in its unit hands over at once, one
// without asks back.
type granted struct{}

func (granted) EvalTurn(ctx context.Context, e agentapi.EvalRun, _ gateway.Person, _ []agentapi.Message, _ string) (agentapi.SaidInApp, error) {
	if e.UnitMD != "# todo" {
		return agentapi.SaidInApp{Answer: "told " + e.UnitMD}, nil
	}
	if len(e.Agent.Grants) == 0 {
		return agentapi.SaidInApp{Answer: "Which one: app or quotes?"}, nil
	}
	e.Fake.Call(ctx, e.Agent.ID(), "ask_agent", []byte(`{"agent":"todo/coder","task":"make it blue"}`))
	return agentapi.SaidInApp{Answer: "The coder is on it."}, nil
}

// TestAUnitsCasesRunOnItsPullRequests: a pull request of todo's config
// that gives the commander a grant there has todo's cases run with main's
// grants and with its own, told todo's unit.md as the case's person sees
// it, and gets the comment and status on todo's config.
func TestAUnitsCasesRunOnItsPullRequests(t *testing.T) {
	cases := `max_turns: 20
cases:
  - name: asks which app
    agent: commander
    person: bob
    say: make the background blue
    expect:
      not: [ask_agent]
      answer: quotes
`
	before := map[string]string{"evals.yaml": cases, "members.yaml": "admins: [bob]\n"}
	after := map[string]string{"evals.yaml": cases, "members.yaml": "admins: [bob]\n",
		"grants.yaml": "- {agent: commander, repo: app, level: propose}\n"}
	u := &units{fakeGit: fakeGit{before: before, after: after, changed: []string{"grants.yaml"}}, platform: files("p")}
	c := &Checker{Git: u, Turns: granted{}, Units: u}
	if err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(u.unitMDs, ",") != "todo as bob" {
		t.Errorf("unit.md read as %q", u.unitMDs)
	}
	if len(u.statuses) != 2 || u.statuses[1] != "warning: 1 of 1 cases passed less often: see the comment" {
		t.Errorf("statuses %q", u.statuses)
	}
	if len(u.comments) != 1 || !strings.Contains(u.comments[0], "each case of todo's evals.yaml") ||
		!strings.Contains(u.comments[0], "| commander | asks which app | 3/3 | 0/3 ← worse |") {
		t.Errorf("comment %q", u.comments)
	}

	// Only the cases changed: they run with the change only.
	u = &units{fakeGit: fakeGit{before: before, after: before, changed: []string{"evals.yaml"}}, platform: files("p")}
	(&Checker{Git: u, Turns: granted{}, Units: u}).Once(context.Background())
	if len(u.comments) != 1 || !strings.Contains(u.comments[0], "| commander | asks which app | — | 3/3 |") || u.statuses[1] != "success: 1 cases, none passed less often" {
		t.Errorf("only cases: %q %q", u.statuses, u.comments)
	}

	// Other files of the unit's config, or a unit without cases: nothing.
	u = &units{fakeGit: fakeGit{before: before, after: before, changed: []string{"stacks/app.yaml"}}, platform: files("p")}
	(&Checker{Git: u, Turns: granted{}, Units: u}).Once(context.Background())
	nocases := map[string]string{"grants.yaml": "[]\n"}
	v := &units{fakeGit: fakeGit{before: nocases, after: nocases, changed: []string{"grants.yaml"}}, platform: files("p")}
	(&Checker{Git: v, Turns: granted{}, Units: v}).Once(context.Background())
	if len(u.statuses)+len(v.statuses) != 0 {
		t.Errorf("nothing to check: %q %q", u.statuses, v.statuses)
	}

	// A case without its agent is refused, and says why.
	bad := map[string]string{"evals.yaml": "cases:\n  - {name: x, say: hi}\n"}
	u = &units{fakeGit: fakeGit{before: bad, after: bad, changed: []string{"evals.yaml"}}, platform: files("p")}
	(&Checker{Git: u, Turns: granted{}, Units: u}).Once(context.Background())
	if len(u.statuses) != 1 || !strings.Contains(u.statuses[0], "agent is required") {
		t.Errorf("no agent: %q", u.statuses)
	}
}

// agentChange is a pull request of garrison/config, and todo's config on
// main with cases of its own.
type agentChange struct {
	units
	unit  map[string]string
	posts []gateway.Post
}

func (a *agentChange) ConfigPulls(_ context.Context, org string) ([]gateway.ConfigPull, error) {
	if org != "garrison" {
		return nil, nil
	}
	return []gateway.ConfigPull{{Number: 7, Title: "Hand work over", HeadSHA: "head", BaseSHA: "base", BaseRef: "main"}}, nil
}
func (a *agentChange) ConfigFilesAt(_ context.Context, org, ref string) (map[string]string, error) {
	if org == "todo" {
		return a.unit, nil
	}
	return a.fakeGit.ConfigFilesAt(context.Background(), org, ref)
}
func (a *agentChange) Post(_ context.Context, p gateway.Post) (gateway.Posted, error) {
	a.posts = append(a.posts, p)
	return gateway.Posted{}, nil
}

// TestAnAgentsChangeRunsUnitsCases: a pull request of garrison/config that
// changes the commander runs todo's own case of it too, before and after;
// its comment shows todo's counts only, and the case's details go into
// todo's feed.
func TestAnAgentsChangeRunsUnitsCases(t *testing.T) {
	a := &agentChange{
		units: units{fakeGit: fakeGit{before: files("Always ask back when unclear."), after: files("Hand work over at once."),
			changed: []string{"agents/commander/prompt.md"}}},
		unit: map[string]string{"evals.yaml": `
cases:
  - name: asks about the secret app
    agent: commander
    person: bob
    say: make the background blue
    expect: { not: [ask_agent] }
  - name: of another agent
    agent: coder
    say: hi
`},
	}
	c := &Checker{Git: a, Turns: turns{}, Units: a, Poster: a}
	if err := c.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.comments) != 1 || !strings.Contains(a.comments[0], "| todo | 3/3 | 0/3 ← worse |") ||
		strings.Contains(a.comments[0], "secret app") {
		t.Errorf("comment %q", a.comments)
	}
	if n := len(a.statuses); n != 2 || a.statuses[1] != "warning: 1 of 1 cases, and the cases of 1 of 1 units, passed less often: see the comment" {
		t.Errorf("statuses %q", a.statuses)
	}
	if len(a.posts) != 1 || a.posts[0].Agent != "todo/commander" || !strings.Contains(a.posts[0].Text, "| commander | asks about the secret app | 3/3 | 0/3 ← worse |") ||
		!strings.Contains(a.posts[0].Text, "garrison/config#7 (Hand work over)") || strings.Contains(a.posts[0].Text, "of another agent") {
		t.Errorf("posts %+v", a.posts)
	}
}
