package agents

import (
	"context"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// mapFiles is a config repo in memory: path -> content.
type mapFiles map[string]string

func (m mapFiles) List(_ context.Context, dir string) ([]Entry, error) {
	seen := map[string]string{}
	for p := range m {
		rest, ok := strings.CutPrefix(p, dir+"/")
		if !ok {
			continue
		}
		name, _, sub := strings.Cut(rest, "/")
		if sub {
			seen[name] = "dir"
		} else {
			seen[name] = "file"
		}
	}
	if len(seen) == 0 {
		return nil, ErrNotExist
	}
	var out []Entry
	for _, n := range sortedKeys(seen) {
		out = append(out, Entry{Name: n, Type: seen[n]})
	}
	return out, nil
}

func (m mapFiles) Read(_ context.Context, p string) (string, error) {
	if s, ok := m[path.Clean(p)]; ok {
		return s, nil
	}
	return "", ErrNotExist
}

var tools = []string{"list_repos", "read_file", "propose_change"}

func skill(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\nlicense: MIT\n---\n# " + name + "\nDo it well.\n"
}

// platformOnly loads garrison's agents from files, as they work in garrison.
func platformOnly(t *testing.T, files mapFiles) ([]Agent, []string) {
	t.Helper()
	got, problems, err := Load(context.Background(), files, files, PlatformUnit, tools)
	if err != nil {
		t.Fatal(err)
	}
	return got, problems
}

func TestNoFolderMeansTheOperator(t *testing.T) {
	got, problems := platformOnly(t, mapFiles{"llm/README.md": "models\n"})
	if len(problems) > 0 || len(got) != 1 {
		t.Fatalf("got %v %v", got, problems)
	}
	if got[0].ID() != "garrison/operator" || !slices.Equal(got[0].Tools, tools) || got[0].Prompt != OperatorPrompt {
		t.Errorf("operator = %+v", got[0])
	}
}

func TestTheWrittenAgentsLoad(t *testing.T) {
	files := mapFiles{}
	for p, c := range PlatformFiles() {
		files[p] = c
	}
	// The gateway's tools, and the agent service's generate_media, generate_speech and web_search; the
	// gateway's own test checks these are all.
	all := []string{"list_units", "read_unit", "list_stacks", "stack_status", "service_logs", "service_usage", "list_snapshots", "take_snapshot",
		"query_metrics", "storage", "list_vulnerabilities", "list_members", "list_models", "list_repos", "list_files", "read_file", "list_changes", "build_log", "read_feed", "chain_runs",
		"propose_change", "propose_patch", "create_unit", "create_repo", "create_branch", "merge_change", "browse", "play", "screenshot", "generate_media", "generate_speech", "web_search", "propose_skill", "propose_chain", "find_blueprints", "read_blueprint", "suggest"}
	got, problems, err := Load(context.Background(), files, files, PlatformUnit, all)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	if want := []string{"coder", "commander", "designer", "herald", "operator", "reviewer", "scout", "sentry"}; len(problems) > 0 || !slices.Equal(names, want) {
		t.Fatalf("got %v, want %v; %v", names, want, problems)
	}
	// Each has a role of its own, and only the tools it needs: only the
	// operator has every one, only the scout the whole internet.
	for _, a := range got {
		if a.Description == "" || strings.TrimSpace(a.Prompt) == "" {
			t.Errorf("%s has no description or prompt", a.Name)
		}
		if a.Name != OperatorName && slices.Contains(a.Tools, "create_unit") {
			t.Errorf("%s may make units", a.Name)
		}
		if (a.Name == "scout") != a.Internet.All {
			t.Errorf("%s reaches %s", a.Name, a.Internet)
		}
		// It searches the web too, through the installation's SearXNG.
		if a.Name == "designer" && (a.Turn != 2*time.Hour || a.Memory != 4<<30) {
			t.Errorf("designer's turn is %s and memory %d: its videos take long, and ffmpeg more than 1 GiB", a.Turn, a.Memory)
		}
		if a.Name == "coder" && (a.Turn != 2*time.Hour || a.Memory != 0) {
			t.Errorf("coder's turn is %s and memory %d: at ten minutes it was cut off in the middle of an app", a.Turn, a.Memory)
		}
		if a.Name == "operator" && (a.Turn != time.Hour || a.Memory != 0) {
			t.Errorf("operator's turn is %s and memory %d: it waits for the coder and then checks what it made", a.Turn, a.Memory)
		}
		if a.Name == "scout" && (a.Turn != 0 || a.Memory != 2<<30) {
			t.Errorf("scout's turn is %s and memory %d: three pages read at once took more than 1 GiB", a.Turn, a.Memory)
		}
		if a.Name != "designer" && a.Name != "coder" && a.Name != "operator" && a.Name != "scout" && (a.Turn != 0 || a.Memory != 0) {
			t.Errorf("%s has a turn or memory of its own: %s, %d", a.Name, a.Turn, a.Memory)
		}
		// What only they need is in images of their own, not in every sandbox.
		if (a.Name == "scout") != slices.Contains(a.Packages, "chromium") || (a.Name == "designer") != slices.Contains(a.Packages, "ffmpeg") {
			t.Errorf("%s has the packages %v", a.Name, a.Packages)
		}
		if a.Name == "scout" && !slices.Contains(a.Tools, "web_search") {
			t.Errorf("the scout has no web_search")
		}
		// Only the herald speaks in public, and a person merges what it
		// writes; it starts from what happened, as do the commander's
		// briefs and the sentry.
		if (a.Name == "herald") != a.Public {
			t.Errorf("%s: public %v", a.Name, a.Public)
		}
		if a.Name == "herald" && (slices.Contains(a.Tools, "merge_change") || !slices.Contains(a.Tools, "read_feed")) {
			t.Errorf("herald's tools: %v", a.Tools)
		}
		if (a.Name == "commander" || a.Name == "sentry") && !slices.Contains(a.Tools, "read_feed") {
			t.Errorf("%s cannot read the feed", a.Name)
		}
		if a.Culture == "" || a.Soul == "" {
			t.Errorf("%s has no culture or no character", a.Name)
		}
	}
	// The leads of the chains propose skills for the agents they ask;
	// the operator, which has every tool, its own; the others none.
	for _, a := range got {
		if lead := a.Name == "coder" || a.Name == "sentry" || a.Name == OperatorName; lead != slices.Contains(a.Tools, "propose_skill") {
			t.Errorf("%s: propose_skill %v, want %v", a.Name, !lead, lead)
		}
	}
	for _, write := range []string{"propose_change", "propose_patch", "merge_change", "screenshot"} {
		for _, name := range []string{"scout"} {
			i := slices.IndexFunc(got, func(a Agent) bool { return a.Name == name })
			if slices.Contains(got[i].Tools, write) {
				t.Errorf("%s, which changes nothing, has %s", name, write)
			}
		}
	}
	// The chain software-updates: the sentry leads it, and may ask the
	// scout and the coder for their steps.
	if s := agentNamed(t, got, "sentry"); len(s.Chains) != 1 || s.Chains[0].Name != "software-updates" || s.Chains[0].Lead != "sentry" || !s.MayAsk("scout") || !s.MayAsk("coder") {
		t.Errorf("sentry: chains %+v, asks %v", s.Chains, s.Asks)
	}
	if s := agentNamed(t, got, "sentry"); s.Chains[0].MergeMode() != MergeReview {
		t.Errorf("software-updates merges by itself: %q", s.Chains[0].Merge)
	}
	// The chain news-page: the coder leads it and merges by itself; the
	// scout, which reads the web, writes nothing, and the coder, which
	// writes, reaches only the package registries.
	coder := agentNamed(t, got, "coder")
	news := slices.IndexFunc(coder.Chains, func(c Chain) bool { return c.Name == "news-page" })
	if news < 0 || coder.Chains[news].Lead != "coder" || coder.Chains[news].MergeMode() != MergeAuto || !coder.MayAsk("scout") ||
		!slices.Contains(coder.Tools, "merge_change") || coder.Internet.All {
		t.Errorf("coder: chains %+v, asks %v, internet %s", coder.Chains, coder.Asks, coder.Internet)
	}
	// The chain research: led by the coder too, merging by itself.
	research := slices.IndexFunc(coder.Chains, func(c Chain) bool { return c.Name == "research" })
	if research < 0 || coder.Chains[research].MergeMode() != MergeAuto || len(coder.Chains[research].Steps) != 3 {
		t.Errorf("coder's chains: %+v", coder.Chains)
	}
	i := slices.IndexFunc(got, func(a Agent) bool { return a.Name == OperatorName })
	if want := Operator(PlatformUnit, all); i < 0 || got[i].Prompt != want.Prompt || !slices.Equal(got[i].Tools, want.Tools) {
		t.Errorf("written operator differs from the built-in one: %+v", got)
	}
	// It knows how to turn a wish into garrison's parts.
	if !slices.ContainsFunc(got[i].Skills, func(s Skill) bool { return s.Name == "build" && strings.Contains(s.Description, "cron") }) {
		t.Errorf("operator skills = %+v", got[i].Skills)
	}
	// The operator and the coder build web apps after the pattern web-app.
	for _, name := range []string{OperatorName, "coder"} {
		a := got[slices.IndexFunc(got, func(a Agent) bool { return a.Name == name })]
		if !slices.ContainsFunc(a.Skills, func(s Skill) bool {
			return s.Name == "web-app" && strings.Contains(s.Description, "server-sent events")
		}) {
			t.Errorf("%s has no skill web-app: %+v", name, a.Skills)
		}
	}
	i = slices.IndexFunc(got, func(a Agent) bool { return a.Name == CommanderName })
	if i < 0 {
		t.Fatalf("no commander in %+v", got)
	}
	c := got[i]
	// It acts only through other agents; its tools only read: which units
	// the person is in, what each is (unit.md), what happened there (its
	// feed, for briefs and retros), how the chains' runs went, where data
	// is (storage), and the models.
	if !c.AsksAny() || !slices.Equal(c.Tools, []string{"list_units", "read_unit", "storage", "list_models", "read_feed", "chain_runs", "propose_chain", "find_blueprints", "read_blueprint", "suggest"}) || c.Prompt != CommanderPrompt || c.Description == "" {
		t.Errorf("commander = %+v", c)
	}
	if !c.MayAsk("todo/developer") || !c.MayAsk("operator") || c.MayAsk("garrison/commander") || c.MayAsk("lab/commander") {
		t.Errorf("the commander may ask others, never itself")
	}
	if !strings.Contains(files["agents/commander/agent.yaml"], "agents: any") {
		t.Errorf("agent.yaml: %s", files["agents/commander/agent.yaml"])
	}
}

// garrison's agents work in every unit, each with that unit's
// grants and routines, and nothing of another's.
func TestTheAgentsWorkInEveryUnit(t *testing.T) {
	platform := mapFiles{
		"agents/operator/agent.yaml": "tools: all\n", "agents/operator/prompt.md": "Operate.\n",
		"agents/designer/agent.yaml": "tools: [read_file]\n", "agents/designer/prompt.md": "Shoot.\n",
		"grants.yaml": "- {agent: operator, repo: control-plane, level: propose}\n",
	}
	lab := mapFiles{
		"members.yaml":  "admins: [alice]\n",
		"grants.yaml":   "- {agent: designer, repo: example, branch: screenshots, level: autonomous, unattended: true}\n",
		"routines.yaml": "- {agent: designer, name: daily, schedule: \"@daily\", owner: alice, task: Take a screenshot.}\n",
	}
	got, problems, err := Load(context.Background(), platform, lab, "lab", tools)
	if err != nil || len(problems) > 0 || len(got) != 2 {
		t.Fatalf("got %+v %v %v", got, problems, err)
	}
	for _, a := range got {
		if a.Unit != "lab" || a.DisplayName() != a.Name {
			t.Errorf("%+v", a)
		}
		switch a.Name {
		case "designer":
			if len(a.Grants) != 1 || a.Grants[0].Repo != "example" || len(a.Routines) != 1 || a.Routines[0].Name != "daily" || !a.NeedsAccount() {
				t.Errorf("media in lab: %+v", a)
			}
		case "operator":
			if len(a.Grants) != 0 || len(a.Routines) != 0 || a.NeedsAccount() {
				t.Errorf("the operator has garrison's grants in lab: %+v", a)
			}
		}
	}
	home, _, _ := Load(context.Background(), platform, platform, PlatformUnit, tools)
	if i := slices.IndexFunc(home, func(a Agent) bool { return a.Name == "operator" }); i < 0 || len(home[i].Grants) != 1 {
		t.Errorf("garrison's own grants: %+v", home)
	}
	sys := System(got[0], "example.com")
	if !strings.Contains(sys, `working in the unit "lab"`) || !strings.Contains(sys, `Pass unit "lab"`) {
		t.Errorf("system prompt:\n%s", sys)
	}
	if sys := System(home[0], "example.com"); !strings.Contains(sys, "no unit in particular") {
		t.Errorf("garrison's system prompt:\n%s", sys)
	}
}

// A unit's own agents folder is refused: the agents are garrison's.
// garrison's problems are not the unit's to fix.
func TestAUnitHasNoAgentsOfItsOwn(t *testing.T) {
	platform := mapFiles{"agents/x/agent.yaml": "tools: [rm_rf]\n", "agents/x/prompt.md": "p", "agents/ok/agent.yaml": "", "agents/ok/prompt.md": "p"}
	lab := mapFiles{"agents/operator/agent.yaml": "tools: all\n", "agents/operator/prompt.md": "Mine.\n"}
	got, problems, err := Load(context.Background(), platform, lab, "lab", tools)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "ok" || got[0].Prompt != "p" {
		t.Errorf("agents %+v", got)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "agents are defined in garrison/config only") {
		t.Errorf("problems %q", problems)
	}
}

func TestAnyStandsAlone(t *testing.T) {
	for _, c := range []struct {
		yaml, want string
	}{
		{"agents: [any, developer]\n", "stands alone"},
		{"agents: [todo/developer]\n", "the agents are all garrison's; name it developer"},
		{"agents: any\n", ""},
	} {
		got, problems := platformOnly(t, mapFiles{"agents/x/agent.yaml": c.yaml, "agents/x/prompt.md": "p"})
		if c.want == "" {
			if len(problems) > 0 || len(got) != 1 || !got[0].AsksAny() {
				t.Errorf("%q: %v %+v", c.yaml, problems, got)
			}
			continue
		}
		if len(got) != 0 || !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, c.want) }) {
			t.Errorf("%q: problems %q, want %q", c.yaml, problems, c.want)
		}
	}
}

func TestAgentsAndSkills(t *testing.T) {
	files := mapFiles{
		"skills/homepage-screenshots/SKILL.md":        skill("homepage-screenshots", "Take screenshots for the homepage."),
		"skills/homepage-screenshots/viewports.yaml":  "desktop: 1440x900\n",
		"skills/unused/SKILL.md":                      skill("unused", "Not named by anyone."),
		"agents/README.md":                            "# Agents\n",
		"agents/marketing/agent.yaml":                 "description: Media\nmodel: gpt-oss:120b\ntools: [read_file, propose_change]\nskills: [homepage-screenshots]\n",
		"agents/marketing/prompt.md":                  "You make the homepage look good.\n",
		"agents/marketing/skills/thumbnail/SKILL.md":  skill("thumbnail", "Make a YouTube thumbnail."),
		"agents/marketing/skills/thumbnail/frame.svg": "<svg/>",
		"agents/reader/agent.yaml":                    "tools: [read_file]\n",
		"agents/reader/prompt.md":                     "You read.\n",
	}
	got, problems, err := Load(context.Background(), files, mapFiles{}, "homepage", tools)
	if err != nil || len(problems) > 0 {
		t.Fatalf("problems %v, err %v", problems, err)
	}
	if len(got) != 2 || got[0].ID() != "homepage/marketing" || got[1].ID() != "homepage/reader" {
		t.Fatalf("got %+v", got)
	}
	m := got[0]
	if m.Model != "gpt-oss:120b" || m.Description != "Media" {
		t.Errorf("marketing = %+v", m)
	}
	if len(m.Skills) != 2 || m.Skills[0].Name != "homepage-screenshots" || m.Skills[0].Dir != "skills/homepage-screenshots" ||
		m.Skills[1].Name != "thumbnail" || m.Skills[1].Dir != "agents/marketing/skills/thumbnail" {
		t.Errorf("skills = %+v", m.Skills)
	}
	if len(got[1].Skills) != 0 {
		t.Errorf("reader got skills %+v", got[1].Skills)
	}
	sys := System(m, "example.com")
	for _, want := range []string{"You are marketing", `unit "homepage"`, "You make the homepage look good.", "- thumbnail: Make a YouTube thumbnail.", "load_skill", "Rules of the platform"} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q:\n%s", want, sys)
		}
	}
	if strings.Contains(System(got[1], "example.com"), "load_skill") {
		t.Error("an agent without skills is told about load_skill")
	}
	// The platform's rules come last, after the agent's own prompt.
	if strings.Index(sys, "Rules of the platform") < strings.Index(sys, "You make the homepage") {
		t.Error("the platform's rules come before the agent's prompt")
	}
}

func TestBadAgentsAreLeftOut(t *testing.T) {
	cases := map[string]struct {
		files mapFiles
		want  string
	}{
		"unknown tool":     {mapFiles{"agents/x/agent.yaml": "tools: [rm_rf]\n", "agents/x/prompt.md": "p"}, `there is no tool "rm_rf"`},
		"unknown field":    {mapFiles{"agents/x/agent.yaml": "tool: [read_file]\n", "agents/x/prompt.md": "p"}, "field tool not found"},
		"no prompt":        {mapFiles{"agents/x/agent.yaml": "tools: []\n"}, "prompt.md is missing"},
		"empty prompt":     {mapFiles{"agents/x/agent.yaml": "tools: []\n", "agents/x/prompt.md": " \n"}, "prompt.md is empty"},
		"no agent.yaml":    {mapFiles{"agents/x/prompt.md": "p"}, "agent.yaml is missing"},
		"bad name":         {mapFiles{"agents/X_1/agent.yaml": "", "agents/X_1/prompt.md": "p"}, "folder name"},
		"tool twice":       {mapFiles{"agents/x/agent.yaml": "tools: [read_file, read_file]\n", "agents/x/prompt.md": "p"}, "listed twice"},
		"bad model":        {mapFiles{"agents/x/agent.yaml": "model: 'a b'\n", "agents/x/prompt.md": "p"}, "not a model name"},
		"repos":            {mapFiles{"agents/x/agent.yaml": "repos: [site]\n", "agents/x/prompt.md": "p"}, "repos is not part of an agent"},
		"grants":           {mapFiles{"agents/x/agent.yaml": "grants: [{repo: todo, level: propose}]\n", "agents/x/prompt.md": "p"}, "grants is not part of an agent: each unit gives them in grants.yaml"},
		"routines":         {mapFiles{"agents/x/agent.yaml": "routines: []\n", "agents/x/prompt.md": "p"}, "routines is not part of an agent"},
		"no shared skill":  {mapFiles{"agents/x/agent.yaml": "skills: [nope]\n", "agents/x/prompt.md": "p"}, `no shared skill "nope"`},
		"skill no front":   {mapFiles{"agents/x/agent.yaml": "", "agents/x/prompt.md": "p", "agents/x/skills/s/SKILL.md": "# s\n"}, "frontmatter"},
		"skill wrong name": {mapFiles{"agents/x/agent.yaml": "", "agents/x/prompt.md": "p", "agents/x/skills/s/SKILL.md": skill("other", "d")}, "differs from its folder"},
		"skill no desc":    {mapFiles{"agents/x/agent.yaml": "", "agents/x/prompt.md": "p", "agents/x/skills/s/SKILL.md": "---\nname: s\n---\n"}, "description is missing"},
		"skill twice": {mapFiles{"skills/s/SKILL.md": skill("s", "d"), "agents/x/agent.yaml": "skills: [s]\n", "agents/x/prompt.md": "p",
			"agents/x/skills/s/SKILL.md": skill("s", "d")}, "both shared and its own"},
		"asks unknown": {mapFiles{"agents/x/agent.yaml": "agents: [nobody]\n", "agents/x/prompt.md": "p"}, "there is no agent nobody"},
		"asks itself":  {mapFiles{"agents/x/agent.yaml": "agents: [garrison/x]\n", "agents/x/prompt.md": "p"}, "does not ask itself"},
	}
	for name, c := range cases {
		c.files["agents/good/agent.yaml"] = "tools: [read_file]\n"
		c.files["agents/good/prompt.md"] = "Good.\n"
		got, problems := platformOnly(t, c.files)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, c.want) }) {
			t.Errorf("%s: problems %q lack %q", name, problems, c.want)
		}
		if !slices.ContainsFunc(got, func(a Agent) bool { return a.Name == "good" }) || slices.ContainsFunc(got, func(a Agent) bool { return a.Name != "good" }) {
			t.Errorf("%s: agents %+v, want only the good one", name, got)
		}
	}
}

func TestAnEmptyFolderMeansNoAgents(t *testing.T) {
	got, problems := platformOnly(t, mapFiles{"agents/README.md": "none here\n"})
	if len(problems) > 0 || len(got) != 0 {
		t.Errorf("got %v %v", got, problems)
	}
}

func TestParseMemory(t *testing.T) {
	for in, want := range map[string]int64{"512Mi": 512 << 20, "4Gi": 4 << 30, "4G": 0, "x": 0, "1.5Gi": 0, "-1Gi": -1 << 30, "": 0} {
		if got := parseMemory(in); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

// The cluster refuses a sandbox with more memory than MaxMemory allows an
// agent.yaml: the two must agree, or an agent that asks for MaxMemory
// never starts.
func TestMaxMemoryIsTheClustersLimit(t *testing.T) {
	raw, err := os.ReadFile("../../../garrison/platform/kubernetes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`compareTo\(quantity\('(\d+)Gi'\)\) <= 0"\s*\n\s*message: "a sandbox has a memory limit`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("no memory limit in garrison-sandboxes")
	}
	if want := fmt.Sprintf("%d", MaxMemory>>30); string(m[1]) != want {
		t.Errorf("the cluster allows %sGi, MaxMemory is %sGi", m[1], want)
	}
}

// TestSampling: agent.yaml's sampling reaches the agent and its requests,
// only what it sets; out of range, the agent is left out and says why.
func TestSampling(t *testing.T) {
	got, problems := platformOnly(t, mapFiles{
		"agents/coder/agent.yaml": "description: Code\ntools: [read_file]\nsampling:\n  temperature: 0.2\n  top_k: 20\n  seed: 7\n",
		"agents/coder/prompt.md":  "You change code.",
		"agents/wild/agent.yaml":  "description: Wild\ntools: [read_file]\nsampling:\n  temperature: 3\n  top_p: 0\n",
		"agents/wild/prompt.md":   "You guess.",
	})
	var coder *Agent
	for i := range got {
		if got[i].Name == "coder" {
			coder = &got[i]
		}
		if got[i].Name == "wild" {
			t.Errorf("wild loaded with %+v", got[i].Sampling)
		}
	}
	if coder == nil {
		t.Fatalf("no coder: %v", problems)
	}
	f := coder.Sampling.Fields()
	if len(f) != 3 || f["temperature"] != 0.2 || f["top_k"] != 20 || f["seed"] != int64(7) {
		t.Errorf("coder's fields %v", f)
	}
	all := strings.Join(problems, "\n")
	if !strings.Contains(all, "temperature 3: from 0 to 2") || !strings.Contains(all, "top_p 0: above 0") {
		t.Errorf("problems %v", problems)
	}
	// An eval's settings go over the agent's own, the rest stays.
	low := 0.0
	if f := coder.Sampling.Over(Sampling{Temperature: &low}).Fields(); f["temperature"] != 0.0 || f["top_k"] != 20 {
		t.Errorf("over: %v", f)
	}
	if f := (Sampling{}).Fields(); len(f) != 0 {
		t.Errorf("none set: %v", f)
	}
}

// An agent may work for hours, a day at most: a turn of three hours is
// given, one of two days is refused.
func TestATurnMayTakeHoursADayAtMost(t *testing.T) {
	got, problems := platformOnly(t, mapFiles{
		"agents/builder/agent.yaml": "tools: [read_file]\nturn: 3h\n", "agents/builder/prompt.md": "Build.\n",
	})
	if len(problems) > 0 || len(got) != 1 || got[0].Turn != 3*time.Hour {
		t.Errorf("3h: %+v %v", got, problems)
	}
	_, problems = platformOnly(t, mapFiles{
		"agents/builder/agent.yaml": "tools: [read_file]\nturn: 48h\n", "agents/builder/prompt.md": "Build.\n",
	})
	if len(problems) != 1 || !strings.Contains(problems[0], `turn "48h"`) {
		t.Errorf("48h: %v", problems)
	}
}
