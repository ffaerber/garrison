package gateway

// The commander proposes a better chain of command from its runs
// (chain_runs): a step skipped or run only when a condition holds, another
// order, another agent. It is a pull request on garrison/config that a root
// admin reviews, changing that one chain's file and nothing else: an agent
// can propose how work is routed, never merge it, and never change tools,
// rights or prompts this way (docs/ideas.md, A mixture of agents).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
)

const (
	// ChainBranch starts the branch of every chain an agent proposes:
	// chain/<chain>-<ms>. The approval check holds such pull requests to
	// that one chain's file.
	ChainBranch = "chain/"
	// MaxChainSize is the most a proposed chain file may hold.
	MaxChainSize = 16 << 10
)

// ChainPath is where the chain name lives in garrison/config.
func ChainPath(name string) string { return agents.ChainsDir + "/" + name + ".yaml" }

// proposeChain runs propose_chain for agent, working for p: a.Chain's
// whole new file in a.Content, why in a.Description.
func (t *Tools) proposeChain(ctx context.Context, p Person, agent *agents.Agent, a args) (string, error) {
	if agent == nil {
		return "", refused{"propose_chain is an agent's tool"}
	}
	if !chainPattern.MatchString(a.Chain) || len(a.Chain) > 40 {
		return "", fmt.Errorf("%w: chain %q is not a chain's name, e.g. news-page", ErrInvalid, a.Chain)
	}
	if len(a.Content) > MaxChainSize {
		return "", fmt.Errorf("%w: the chain is %d KB; keep it under %d KB", ErrInvalid, len(a.Content)>>10, MaxChainSize>>10)
	}
	if strings.TrimSpace(a.Description) == "" {
		return "", fmt.Errorf("%w: say in description why, each change with the runs behind it", ErrInvalid)
	}
	defs, err := t.Gitea.Definitions(ctx)
	if err != nil {
		return "", err
	}
	if _, ok := agents.ChainNamed(defs, a.Chain); !ok {
		return "", fmt.Errorf("%w: garrison has no chain %q; propose_chain changes a chain that runs, from its runs", ErrInvalid, a.Chain)
	}
	if _, why := agents.ParseChain(a.Chain, a.Content, defs); len(why) > 0 {
		return "", fmt.Errorf("%w: the new %s is wrong: %s. Start from the file chain_runs shows, and change only what the runs support", ErrInvalid, ChainPath(a.Chain), strings.Join(why, "; "))
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = fmt.Sprintf("The chain %s, from its runs", a.Chain)
	}
	note := fmt.Sprintf("Proposed by the agent %s, working for %s, through propose_chain, from the chain's runs (chain_runs). It changes only %s, nothing of the agents' tools, rights or prompts. A root admin reviews it; it is never merged by itself. The next review shows whether its runs went better.",
		agent.ID(), p.asker(), ChainPath(a.Chain))
	branch := fmt.Sprintf("%s%s-%d", ChainBranch, a.Chain, time.Now().UnixNano()/1e6)
	// The platform's account opens it: no agent and no person of a unit may
	// write to garrison/config, and the person asking did not write it.
	c, err := t.Gitea.Propose(ctx, "", PlatformUnit, ConfigRepo, ChainPath(a.Chain), a.Content, title, a.Description, branch, note)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Opened change %s/%s#%d with the chain %s. Nothing is changed yet: a root admin must review and merge it; its next runs follow it after that.\n%s",
		c.Unit, c.Repo, c.Number, a.Chain, t.links(c)), nil
}

// chainOnly says why a pull request on garrison/config from a chain branch
// may not be merged: anything but the one chain file its branch names, so
// that nothing rides on propose_chain's file. "" if it may.
func chainOnly(branch string, files []string) string {
	rest := strings.TrimPrefix(branch, ChainBranch)
	name := rest
	if i := strings.LastIndex(rest, "-"); i > 0 {
		name = rest[:i]
	}
	for _, f := range files {
		if f != ChainPath(name) {
			return "a chain branch changes only " + ChainPath(name) + ", not " + f
		}
	}
	return ""
}

// chainFile is the chain's file as it is on main, for chain_runs, so that
// a proposal starts from it; "" if it cannot be read.
func (t *Tools) chainFile(ctx context.Context, chain string) string {
	if t.Gitea == nil {
		return ""
	}
	raw, err := t.Gitea.File(ctx, PlatformUnit, ConfigRepo, ChainPath(chain))
	if err != nil {
		return ""
	}
	return raw
}
