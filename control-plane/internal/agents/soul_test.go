package agents

import (
	"context"
	"strings"
	"testing"

	"garrison/templates"
)

// An agent's soul.md is its character: optional, short, and in its system
// prompt before what it does, which with the platform's rules comes first.
func TestAnAgentHasACharacter(t *testing.T) {
	platform := mapFiles{
		"agents/commander/agent.yaml": "tools: [read_file]\n", "agents/commander/prompt.md": "Find the agent.\n",
		"agents/commander/soul.md": "You are decisive.\n",
		"agents/plain/agent.yaml":  "", "agents/plain/prompt.md": "Help.\n",
		"agents/chatty/agent.yaml": "", "agents/chatty/prompt.md": "Talk.\n",
		"agents/chatty/soul.md": strings.Repeat("Very chatty. ", 400),
	}
	got, problems, err := Load(context.Background(), platform, platform, PlatformUnit, tools)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "soul.md is longer than") {
		t.Errorf("problems %q", problems)
	}
	byName := map[string]Agent{}
	for _, a := range got {
		byName[a.Name] = a
	}
	cmd, ok := byName["commander"]
	if !ok || cmd.Soul != "You are decisive." {
		t.Fatalf("commander %+v", cmd)
	}
	sys := System(cmd, "example.com")
	soul, work := strings.Index(sys, "You are decisive."), strings.Index(sys, "Find the agent.")
	if soul < 0 || work < soul || !strings.Contains(sys, "never what you do") {
		t.Errorf("system prompt:\n%s", sys)
	}
	if p, ok := byName["plain"]; !ok || p.Soul != "" || strings.Contains(System(p, "example.com"), "Your character") {
		t.Errorf("an agent without soul.md: %+v", p)
	}
}

// Each of the default agents has a character, and the operator garrison
// falls back on keeps its own.
func TestTheDefaultAgentsHaveCharacters(t *testing.T) {
	files := templates.Files(templates.Platform)
	for _, name := range []string{"commander", "coder", "designer", "operator", "scout", "sentry"} {
		s := files[Dir+"/"+name+"/"+SoulFile]
		if strings.TrimSpace(s) == "" || len(s) > maxSoul {
			t.Errorf("%s/soul.md: %d bytes", name, len(s))
		}
	}
	if !strings.Contains(System(Operator("lab", tools), "example.com"), OperatorSoul) || OperatorSoul == "" {
		t.Error("the fallback operator has no character")
	}
}

// conventions.md is in every agent's prompt, after its work and before how
// Garrison works; one longer than a page is left out and named.
func TestEveryAgentKnowsTheConventions(t *testing.T) {
	platform := mapFiles{
		"conventions.md":      "One unit per purpose.\n",
		"agents/a/agent.yaml": "", "agents/a/prompt.md": "Work.\n",
		"agents/b/agent.yaml": "", "agents/b/prompt.md": "Work.\n",
	}
	got, problems, err := Load(context.Background(), platform, platform, PlatformUnit, tools)
	if err != nil || len(problems) != 0 || len(got) != 2 {
		t.Fatalf("%+v %q %v", got, problems, err)
	}
	for _, a := range got {
		sys := System(a, "example.com")
		work, conv, how := strings.Index(sys, "Work."), strings.Index(sys, "One unit per purpose."), strings.Index(sys, "How Garrison works:")
		if work < 0 || conv < work || how < conv {
			t.Errorf("%s:\n%s", a.Name, sys)
		}
	}
	platform["conventions.md"] = strings.Repeat("One unit per purpose. ", 300)
	got, problems, _ = Load(context.Background(), platform, platform, PlatformUnit, tools)
	if len(got) != 2 || got[0].Conventions != "" || len(problems) != 1 || !strings.Contains(problems[0], "conventions.md is longer") {
		t.Errorf("%+v %q", got, problems)
	}
	if Conventions == "" || len(Conventions) > maxSoul || !strings.Contains(System(Operator("lab", tools), "example.com"), Conventions) {
		t.Errorf("the default conventions: %d bytes", len(Conventions))
	}
}

// culture.md is what every agent shares: first in each system prompt,
// before its character; an agent that speaks in public never merges.
func TestTheCrewSharesACulture(t *testing.T) {
	platform := mapFiles{
		"culture.md":          "We tell the truth.\n",
		"agents/a/agent.yaml": "", "agents/a/prompt.md": "Work.\n", "agents/a/soul.md": "Calm.\n",
		"agents/voice/agent.yaml": "public: true\ntools: [read_file]\n", "agents/voice/prompt.md": "Speak.\n",
		"agents/loud/agent.yaml": "public: true\ntools: [propose_change]\n", "agents/loud/prompt.md": "Speak.\n",
	}
	got, problems, err := Load(context.Background(), platform, platform, PlatformUnit, append(tools, "merge_change"))
	if err != nil || len(problems) != 0 || len(got) != 3 {
		t.Fatalf("%+v %q %v", got, problems, err)
	}
	for _, a := range got {
		sys := System(a, "example.com")
		culture, soul, work := strings.Index(sys, "We tell the truth."), strings.Index(sys, "Calm."), strings.Index(sys, a.Prompt)
		if a.Culture != "We tell the truth." || culture < 0 || work < culture || (a.Name == "a" && (soul < culture || work < soul)) {
			t.Errorf("%s:\n%s", a.Name, sys)
		}
		if a.Public != (a.Name != "a") {
			t.Errorf("%s: public %v", a.Name, a.Public)
		}
	}
	platform["agents/loud/agent.yaml"] = "public: true\ntools: [propose_change, merge_change]\n"
	platform["culture.md"] = strings.Repeat("We tell the truth. ", 300)
	got, problems, _ = Load(context.Background(), platform, platform, PlatformUnit, append(tools, "merge_change"))
	if len(got) != 2 || len(problems) != 2 || !strings.Contains(strings.Join(problems, " "), "merged by a person") ||
		!strings.Contains(strings.Join(problems, " "), "culture.md is longer") || got[0].Culture != "" {
		t.Errorf("%+v %q", got, problems)
	}
}
