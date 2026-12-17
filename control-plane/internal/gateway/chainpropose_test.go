package gateway

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver/gittest"
)

// newsChain is garrison/config's chains/news.yaml in skillConfig.
const newsChain = `description: Keeps a news page current
when: someone asks what is new
lead: coder
steps:
  - {agent: coder, does: Read the topics.}
  - {agent: scout, does: Find what is new.}
  - {agent: coder, does: Write it.}
`

// The commander proposes a chain from its runs: the platform's account
// opens it on a branch of its own, for a root admin; a wrong chain, one
// that does not exist or one without its reasons is refused.
func TestTheCommanderProposesAChain(t *testing.T) {
	env, tools := skillGit(t)
	commander := &agents.Agent{Unit: "research", Name: "commander", Tools: []string{"chain_runs", "propose_chain"}}
	alice := Person{Name: "alice"}
	propose := func(a args) (string, error) { return tools.proposeChain(context.Background(), alice, commander, a) }

	better := strings.Replace(newsChain, "does: Find what is new.}", "does: Find what is new., when: topics.md changed since the last run}", 1)
	out, err := propose(args{Chain: "news", Content: better, Description: "The scout found nothing new in 4 of the last 5 runs."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Opened change garrison/config#1 with the chain news") || !strings.Contains(out, "a root admin must review") {
		t.Errorf("answer: %s", out)
	}
	ch, files := proposed(t, env)
	if len(files) != 1 || files["chains/news.yaml"] != better || !strings.HasPrefix(ch.Head, "chain/news-") {
		t.Errorf("the change %s: %v", ch.Head, files)
	}
	if chainOnly(ch.Head, []string{"chains/news.yaml"}) != "" {
		t.Error("its own branch is refused")
	}
	if ch.Author != gittest.Platform {
		t.Errorf("opened by %q", ch.Author)
	}
	if !strings.Contains(ch.Body, "4 of the last 5 runs") || !strings.Contains(ch.Body, "Proposed by the agent research/commander, working for alice") {
		t.Errorf("the change's description: %s", ch.Body)
	}

	for why, a := range map[string]args{
		"garrison has no chain":      {Chain: "other", Content: newsChain, Description: "d"},
		"say in description why":     {Chain: "news", Content: better},
		"is not a chain's name":      {Chain: "../agents/coder/agent", Content: newsChain, Description: "d"},
		"there is no agent \"poet\"": {Chain: "news", Content: strings.Replace(newsChain, "agent: scout", "agent: poet", 1), Description: "d"},
		"has no when":                {Chain: "news", Content: strings.Replace(newsChain, "does: Read the topics.}", "does: Read the topics., when: always}", 1), Description: "d"},
		"keep it under":              {Chain: "news", Content: newsChain + "# " + strings.Repeat("x", MaxChainSize), Description: "d"},
	} {
		if _, err := propose(a); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", why, err)
		}
	}
	if _, err := tools.proposeChain(context.Background(), alice, nil, args{Chain: "news"}); err == nil {
		t.Error("without an agent")
	}
}

// The approval check holds a chain branch to its one chain file.
func TestChainOnly(t *testing.T) {
	if why := chainOnly("chain/news-page-1764900000000", []string{"chains/news-page.yaml"}); why != "" {
		t.Error(why)
	}
	for _, f := range []string{"chains/research.yaml", "agents/scout/agent.yaml", "agents/coder/prompt.md", "chains/news-page.yml"} {
		if chainOnly("chain/news-page-1764900000000", []string{"chains/news-page.yaml", f}) == "" {
			t.Errorf("%s rides along", f)
		}
	}
}
