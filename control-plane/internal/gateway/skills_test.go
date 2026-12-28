package gateway

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
)

// skillConfig is garrison/config with a scout that has a shared skill.
var skillConfig = map[string]string{
	"agents/scout/agent.yaml":  "description: Web\ntools: []\ninternet: all\nskills: [find]\n",
	"agents/scout/prompt.md":   "You search.\n",
	"agents/coder/agent.yaml":  "description: Code\ntools: [read_file, propose_skill]\nagents: [scout]\n",
	"agents/coder/prompt.md":   "You code.\n",
	"agents/sentry/agent.yaml": "description: Watch\ntools: [read_file]\n",
	"agents/sentry/prompt.md":  "You watch.\n",
	"skills/find/SKILL.md":     "---\nname: find\ndescription: Finding things.\n---\nLook.\n",
	"blueprints/areas.yaml":    "home: the house\n",
	"chains/news.yaml":         newsChain,
}

// skillGit is a Git server with garrison/config as skillConfig, and tools
// on it.
func skillGit(t *testing.T) (*gittest.Env, *Tools) {
	env, g := newGit(t)
	env.Repo("garrison", "config", skillConfig)
	return env, &Tools{Git: g, Dashboard: "https://garrison.home.test"}
}

// proposed is the one open change of garrison/config, with the files it
// changes and their content at its head.
func proposed(t *testing.T, env *gittest.Env) (gitserver.ChangeOut, map[string]string) {
	t.Helper()
	chs := env.Changes("garrison", "config", "open")
	if len(chs) != 1 {
		t.Fatalf("%d changes open", len(chs))
	}
	files, err := env.Git.ChangeFiles(context.Background(), "garrison", "config", chs[0].Number)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = env.Read("garrison", "config", f.Path, chs[0].Head)
	}
	return chs[0], out
}

const germanSources = "---\nname: german-sources\ndescription: Searching for German news and prices.\n---\nSearch in German too, and try the sites' own search.\n"

func TestAgentsProposeSkills(t *testing.T) {
	env, tools := skillGit(t)
	coder := &agents.Agent{Unit: "homepage", Name: "coder", Asks: []string{"scout"}, Tools: []string{"read_file", "propose_skill"}}
	alice := Person{Name: "alice"}
	propose := func(a args) (string, error) { return tools.proposeSkill(context.Background(), alice, coder, a) }

	out, err := propose(args{Agent: "scout", Skill: "german-sources", Content: germanSources, Description: "It came back empty twice on German topics."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Opened change garrison/config#1 with the skill german-sources of scout") || !strings.Contains(out, "a root admin must review") {
		t.Errorf("answer: %s", out)
	}
	ch, files := proposed(t, env)
	if len(files) != 1 || files["agents/scout/skills/german-sources/SKILL.md"] != germanSources || !strings.HasPrefix(ch.Head, "skill/scout/german-sources-") {
		t.Errorf("the change %s: %v", ch.Head, files)
	}
	// The platform's account writes it, never the person's or an agent's.
	if ch.Author != gittest.Platform {
		t.Errorf("opened by %q", ch.Author)
	}
	if !strings.Contains(ch.Body, "It came back empty twice") || !strings.Contains(ch.Body, "Proposed by the agent homepage/coder, working for alice") {
		t.Errorf("the change's description: %s", ch.Body)
	}
	env.Git.CloseChange(context.Background(), "garrison", "config", ch.Number)

	for why, a := range map[string]args{
		"you may propose skills only for yourself and the agents you ask": {Agent: "sentry", Skill: "x", Content: "---\nname: x\ndescription: y\n---\n", Description: "d"},
		"its frontmatter names it":     {Agent: "scout", Skill: "other", Content: germanSources, Description: "d"},
		"must start with frontmatter":  {Agent: "scout", Skill: "x", Content: "just text", Description: "d"},
		"already has the shared skill": {Agent: "scout", Skill: "find", Content: "---\nname: find\ndescription: y\n---\n", Description: "d"},
		"say in description why":       {Agent: "scout", Skill: "german-sources", Content: germanSources},
		"lowercase letters":            {Agent: "scout", Skill: "../coder", Content: germanSources, Description: "d"},
		"keep it under":                {Agent: "scout", Skill: "big", Content: "---\nname: big\ndescription: y\n---\n" + strings.Repeat("x", MaxSkillSize), Description: "d"},
		"garrison has no agent":        {Agent: "coder2", Skill: "x", Content: "---\nname: x\ndescription: y\n---\n", Description: "d"},
	} {
		if a.Agent == "coder2" {
			coder.Asks = append(coder.Asks, "coder2")
		}
		if _, err := propose(a); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", why, err)
		}
	}
	// For itself, by default.
	if _, err := propose(args{Skill: "tests", Content: "---\nname: tests\ndescription: Running the tests.\n---\nRun them.\n", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, files := proposed(t, env); len(files) != 1 || files["agents/coder/skills/tests/SKILL.md"] == "" {
		t.Errorf("its own: %v", files)
	}
	if _, err := tools.proposeSkill(context.Background(), alice, nil, args{Skill: "x"}); err == nil {
		t.Error("without an agent")
	}
}

// The approval check holds a skill branch to agents' own SKILL.md files.
func TestSkillOnly(t *testing.T) {
	if why := skillOnly([]string{"agents/scout/skills/a/SKILL.md", "agents/coder/skills/b/SKILL.md"}); why != "" {
		t.Error(why)
	}
	for _, f := range []string{"agents/scout/agent.yaml", "agents/scout/prompt.md", "skills/find/SKILL.md", "agents/scout/skills/a/run.sh", "chains/x.yaml", "agents/scout/skills/a/b/SKILL.md"} {
		if skillOnly([]string{"agents/scout/skills/a/SKILL.md", f}) == "" {
			t.Errorf("%s rides along", f)
		}
	}
}
