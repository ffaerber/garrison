package agents

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// unitFiles is a unit's config (mapFiles) and its other repos, by name.
type unitFiles struct {
	mapFiles
	unit  string
	repos map[string]mapFiles
}

func (u unitFiles) Unit() string { return u.unit }

func (u unitFiles) Repos(context.Context) ([]string, error) {
	return append([]string{"config"}, sortedKeys(u.repos)...), nil
}

func (u unitFiles) ReadRepo(ctx context.Context, repo, path string) (string, error) {
	f, ok := u.repos[repo]
	if !ok {
		return "", ErrNotExist
	}
	return f.Read(ctx, path)
}

const newsUpkeep = `fresh:
  - file: news.yaml
    within: 2d
tasks:
  - name: news
    chain: news-page
    every: 1d
    do: Update the news from topics.md.
  - name: topics
    chain: news-page
    on_push: [topics.md]
    do: The topics changed; update the news for them.
  - name: stale
    chain: news-page
    on_stale: true
    do: The news went stale; update them, and say why it stopped.
  - name: deps
    every: 1w
    do: Update the dependencies and run the tests.
`

// A repo's upkeep.yaml becomes routines of its unit, for the unit's first
// admin, each allowed to propose into its repo with nobody watching.
func TestARepoSaysWhatItNeeds(t *testing.T) {
	platform := mapFiles{
		"agents/coder/agent.yaml": "tools: [read_file, propose_change]\n", "agents/coder/prompt.md": "Code.\n",
		"agents/scout/agent.yaml": "tools: [read_file]\n", "agents/scout/prompt.md": "Search.\n",
		"chains/news-page.yaml": "description: Keeps a news page current\nlead: coder\nwhen: news\nmerge: auto\nsteps:\n  - {agent: coder, does: Read the topics.}\n  - {agent: scout, does: Search.}\n",
	}
	defs, problems, err := Definitions(context.Background(), platform, tools)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %q", err, problems)
	}
	unit := unitFiles{unit: "research", mapFiles: mapFiles{"members.yaml": "admins: [alice]\nmembers: [bob]\n"},
		repos: map[string]mapFiles{"news": {UpkeepFile: newsUpkeep}, "plain": {"README.md": "x"}}}
	grants, routines, problems, err := Bindings(context.Background(), unit, defs)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %q", err, problems)
	}
	names := map[string]Routine{}
	for _, r := range routines["coder"] {
		names[r.Name] = r
	}
	daily, push, stale, deps := names["upkeep-news-news"], names["upkeep-news-topics"], names["upkeep-news-stale"], names["upkeep-news-deps"]
	if daily.Every != 24*time.Hour || daily.Owner != "alice" || !strings.HasPrefix(daily.Task, "Run the chain news-page. Upkeep of research/news") {
		t.Errorf("daily: %+v", daily)
	}
	if push.OnPush == nil || push.OnPush.Repo != "news" || push.OnPush.Branch != "main" || !slices.Equal(push.OnPush.Paths, []string{"topics.md"}) {
		t.Errorf("on a push: %+v", push)
	}
	if stale.OnAlert["alertname"] != StaleAlert || stale.OnAlert["repo"] != "news" {
		t.Errorf("when stale: %+v", stale)
	}
	if deps.Every != 7*24*time.Hour || deps.Agent != "coder" {
		t.Errorf("dependencies: %+v", deps)
	}
	if g := grants["coder"]; len(g) != 1 || g[0].Repo != "news" || g[0].Level != LevelPropose || !g[0].Unattended {
		t.Errorf("grants: %+v", grants)
	}

	// The unit decides: another owner, or none of it.
	unit.mapFiles[UpkeepFile] = "owner: bob\n"
	_, routines, _, _ = Bindings(context.Background(), unit, defs)
	if r := routines["coder"]; len(r) != 4 || r[0].Owner != "bob" {
		t.Errorf("owned by bob: %+v", r)
	}
	unit.mapFiles[UpkeepFile] = "off: true\n"
	grants, routines, _, _ = Bindings(context.Background(), unit, defs)
	if len(routines["coder"]) != 0 || len(grants["coder"]) != 0 {
		t.Errorf("off: %+v %+v", routines, grants)
	}

	// What is wrong in a repo's file is named, and leaves its tasks out.
	delete(unit.mapFiles, UpkeepFile)
	unit.repos["news"] = mapFiles{UpkeepFile: "tasks:\n  - name: Bad Name\n    every: often\n"}
	_, routines, problems, _ = Bindings(context.Background(), unit, defs)
	if len(routines["coder"]) != 0 || !strings.Contains(strings.Join(problems, " "), "news/.garrison/upkeep.yaml: tasks[0]: name") ||
		!strings.Contains(strings.Join(problems, " "), "every") || !strings.Contains(strings.Join(problems, " "), "do says") {
		t.Errorf("problems: %q", problems)
	}
}

// A repo turns on updates of what it is built from in .garrison/upkeep.yaml:
// a routine of the chain dependency-updates, held to the repo's merge, and
// only of releases at least min_age old. The legacy upkeep.yaml at the top
// is read when .garrison has none.
func TestRepoUpdates(t *testing.T) {
	platform := mapFiles{
		"agents/coder/agent.yaml": "tools: [read_file, propose_change]\n", "agents/coder/prompt.md": "Code.\n",
		"agents/scout/agent.yaml": "tools: [read_file]\n", "agents/scout/prompt.md": "Search.\n",
		"chains/dependency-updates.yaml": "description: Updates what a repo is built from\nlead: coder\nwhen: updates\nmerge: review\nsteps:\n  - {agent: coder, does: List.}\n  - {agent: scout, does: Look.}\n",
	}
	defs, problems, err := Definitions(context.Background(), platform, tools)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %q", err, problems)
	}
	unit := unitFiles{unit: "opensource", mapFiles: mapFiles{"members.yaml": "admins: [alice]\n"}, repos: map[string]mapFiles{
		"tts": {RepoUpkeepFile: "updates:\n  merge: auto\n  do: The CUDA image and torch's wheels move together.\n", LegacyRepoUpkeepFile: "tasks: []\n"},
		"old": {LegacyRepoUpkeepFile: "updates: {schedule: \"0 5 * * 1\", min_age: 3w, files: [go.mod]}\n"},
	}}
	_, routines, problems, err := Bindings(context.Background(), unit, defs)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %q", err, problems)
	}
	names := map[string]Routine{}
	for _, r := range routines["coder"] {
		names[r.Name] = r
	}
	tts, old := names["upkeep-tts-updates"], names["upkeep-old-updates"]
	if tts.Chain != UpdatesChain || tts.Merge != MergeAuto || tts.Every != 7*24*time.Hour || tts.Owner != "alice" ||
		!strings.Contains(tts.Task, "at least 2w ago") || !strings.Contains(tts.Task, "move together") || !strings.Contains(tts.Task, "Dockerfile FROM") {
		t.Errorf("tts, from .garrison: %+v", tts)
	}
	if old.Merge != MergeReview || old.Cron == nil || !strings.Contains(old.Task, "only go.mod") || !strings.Contains(old.Task, "at least 3w ago") {
		t.Errorf("old, from the top: %+v", old)
	}

	for in, want := range map[string]string{
		"updates: {merge: whenever}\n":                                 "merge is one of",
		"updates: {min_age: 12h}\n":                                    "at least 1d",
		"updates: {every: 1w, schedule: \"0 5 * * 1\"}\n":              "not both",
		"updates: {files: [../etc]}\n":                                 "files[0]",
		"tasks:\n  - {name: updates, every: 1d, do: x}\nupdates: {}\n": "as the updates' routine is",
	} {
		if _, why := ParseUpkeep([]byte(in)); !strings.Contains(strings.Join(why, " "), want) {
			t.Errorf("%q: %q", in, why)
		}
	}
	if _, why := checkRoutines([]Routine{{Name: "x", Agent: "coder", Raw: "1h", Merge: MergeAuto, Task: "t"}}); !strings.Contains(strings.Join(why, " "), "merge needs a chain") {
		t.Errorf("merge without a chain: %q", why)
	}
}

// platformFiles are garrison's config and repos: no members.yaml, and an
// owner all the same.
type platformFiles struct{ unitFiles }

func (platformFiles) Owner(context.Context) (string, error) { return "alice", nil }

// A system stack says itself whether its updates merge by themselves: then
// the coder may merge versions there with nobody watching, and nothing else;
// never into the control plane, and not where a person reviews.
func TestSystemStacksUpdate(t *testing.T) {
	platform := mapFiles{
		"agents/coder/agent.yaml": "tools: [read_file, propose_change]\n", "agents/coder/prompt.md": "Code.\n",
		"agents/scout/agent.yaml": "tools: [read_file]\n", "agents/scout/prompt.md": "Search.\n",
		"chains/dependency-updates.yaml": "description: Updates what a repo is built from\nlead: coder\nwhen: updates\nmerge: review\nsteps:\n  - {agent: coder, does: List.}\n  - {agent: scout, does: Look.}\n",
	}
	defs, _, err := Definitions(context.Background(), platform, tools)
	if err != nil {
		t.Fatal(err)
	}
	f := platformFiles{unitFiles{unit: PlatformUnit, mapFiles: platform, repos: map[string]mapFiles{
		"grafana":        {RepoUpkeepFile: "updates: {merge: auto}\n"},
		"keycloak":       {RepoUpkeepFile: "updates: {merge: review}\n"},
		ControlPlaneRepo: {RepoUpkeepFile: "updates: {merge: auto}\n"},
	}}}
	grants, routines, problems, err := Bindings(context.Background(), f, defs)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %q", err, problems)
	}
	merges := map[string]bool{}
	for _, g := range grants["coder"] {
		if g.Level == LevelPropose {
			continue
		}
		merges[g.Repo] = true
		if !g.Images || !g.Unattended || g.Branch != "main" || g.For != ForAdmins {
			t.Errorf("grant: %+v", g)
		}
	}
	if len(merges) != 1 || !merges["grafana"] {
		t.Errorf("merges by itself into %v", merges)
	}
	for _, r := range routines["coder"] {
		if r.Owner != "alice" || !strings.Contains(r.Task, "only at the image: lines") {
			t.Errorf("%s: %+v", r.Name, r)
		}
		if auto := strings.Contains(r.Task, "goes back"); auto != (r.Merge == MergeAuto) {
			t.Errorf("%s: says it merges: %v", r.Name, auto)
		}
	}
	if len(routines["coder"]) != 3 {
		t.Errorf("routines: %+v", routines)
	}
}

func TestSpans(t *testing.T) {
	for in, want := range map[string]time.Duration{"2d": 48 * time.Hour, "1w": 7 * 24 * time.Hour, "12h": 12 * time.Hour, "30m": 30 * time.Minute} {
		if got, err := ParseDays(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0d", "-1d", "soon", "2x"} {
		if _, err := ParseDays(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}
