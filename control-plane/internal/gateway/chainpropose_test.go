package gateway

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
)

// newsChain is garrison/config's chains/news.yaml in skillGitea.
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
	fg := &skillGitea{}
	srv := httptest.NewServer(fg)
	defer srv.Close()
	tools := &Tools{Gitea: &Gitea{URL: srv.URL, User: "admin", Password: "pw"}, Dashboard: "https://home.test"}
	commander := &agents.Agent{Unit: "research", Name: "commander", Tools: []string{"chain_runs", "propose_chain"}}
	alice := Person{Name: "alice"}
	propose := func(a args) (string, error) { return tools.proposeChain(context.Background(), alice, commander, a) }

	better := strings.Replace(newsChain, "does: Find what is new.}", "does: Find what is new., when: topics.md changed since the last run}", 1)
	out, err := propose(args{Chain: "news", Content: better, Description: "The scout found nothing new in 4 of the last 5 runs."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Opened change garrison/config#12 with the chain news") || !strings.Contains(out, "a root admin must review") {
		t.Errorf("answer: %s", out)
	}
	if len(fg.writes) != 1 || len(fg.pulls) != 1 {
		t.Fatalf("writes %v, pulls %v", fg.writes, fg.pulls)
	}
	wr, pr := fg.writes[0], fg.pulls[0]
	content, _ := base64.StdEncoding.DecodeString(wr["content"].(string))
	if wr["path"] != "chains/news.yaml" || string(content) != better || !strings.HasPrefix(wr["new_branch"].(string), "chain/news-") {
		t.Errorf("the write: %v", wr)
	}
	if chainOnly(wr["new_branch"].(string), []string{"chains/news.yaml"}) != "" {
		t.Error("its own branch is refused")
	}
	for _, as := range fg.sudo {
		if as != "" {
			t.Errorf("written as %q", as)
		}
	}
	if body := pr["body"].(string); !strings.Contains(body, "4 of the last 5 runs") || !strings.Contains(body, "Proposed by the agent research/commander, working for alice") {
		t.Errorf("the pull request's description: %s", body)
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
