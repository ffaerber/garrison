package gateway

import (
	"context"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"log"
	"strings"
)

// keepCurrent brings the open changes of proposals (branches change/ and
// agent/) up to date with their base branch when it has moved: the Git
// server merges the base into the branch, as the change's author. Where they
// conflict, the gateway repairs what it can (conflicts.go): a change already
// on the base is closed, one whose conflicts are all in the lists of a
// unit's config is made again on the base; the rest it says once in the
// pull request, and in the feed, for a person or an agent to resolve. So a
// proposal keeps showing what it would change today, and its preview runs
// on top of what the base has become. A config's changes are left as they
// are while they merge cleanly: they wait for an approval, which a new head
// would undo; one that conflicts cannot be merged anyway.
func (m *Members) keepCurrent(ctx context.Context, ns string) error {
	g := m.Gitea
	if m.current == nil {
		m.current = map[string]string{}
	}
	repos, err := g.Repos(ctx, "", ns)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range repos {
		if r.Empty {
			continue
		}
		prs, err := g.Git.Changes(ctx, ns, r.Name, gitserver.ChangeQuery{Status: true})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(prs) == 0 {
			continue
		}
		branches, err := g.Git.Branches(ctx, ns, r.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		tips := map[string]string{}
		for _, b := range branches {
			tips[b.Name] = b.SHA
		}
		for _, pr := range prs {
			if !strings.HasPrefix(pr.Head, ChangeBranch) && !strings.HasPrefix(pr.Head, "agent/") && !strings.HasPrefix(pr.Head, PublicBranch) {
				continue
			}
			baseSHA := tips[pr.Base]
			if baseSHA == "" || pr.HeadSHA == "" {
				continue
			}
			cmp, err := g.Git.Compare(ctx, ns, r.Name, baseSHA, pr.HeadSHA)
			if err != nil || cmp.MergeBase == "" || cmp.MergeBase == baseSHA {
				continue // up to date
			}
			key := fmt.Sprintf("%s/%s#%d", ns, r.Name, pr.Number)
			state := pr.HeadSHA + " " + baseSHA
			if m.current[key] == state {
				continue // tried already, for these commits
			}
			number := int(pr.Number)
			c := conflictPR{Number: number, Title: pr.Title, Body: pr.Body, Author: pr.Author, Head: pr.Head, HeadSHA: pr.HeadSHA,
				Base: pr.Base, BaseSHA: baseSHA, MergeBase: cmp.MergeBase}
			if !pr.Status.Conflicts {
				// The same change merged meanwhile by another change does
				// not conflict (both add the same): nothing is left to do,
				// and it is closed, saying so.
				m.current[key] = state
				if done, err := m.closeIfDone(ctx, ns, r.Name, c); err != nil {
					logRepair(key, "cannot tell whether it is on "+pr.Base+" already: "+err.Error())
				} else if done != "" {
					logRepair(key, done)
					m.recordConflict(ctx, ns, r.Name, number, "ok", done, "")
					continue
				}
				if r.Name == ConfigRepo {
					continue // it waits for its approval as it is
				}
			}
			m.current[key] = state
			if r.Name == ConfigRepo {
				m.handleConflict(ctx, ns, r.Name, key, c)
				continue
			}
			_, err = g.as(pr.Author).UpdateChange(ctx, ns, r.Name, pr.Number)
			switch {
			case err == nil:
				log.Printf("changes: brought %s up to date with %s", key, pr.Base)
			case errors.Is(err, gitserver.ErrConflict):
				m.handleConflict(ctx, ns, r.Name, key, c)
			default:
				log.Printf("changes: cannot bring %s up to date as %s: %v", key, pr.Author, err)
			}
		}
	}
	return errors.Join(errs...)
}

// handleConflict repairs a pull request that conflicts with its base, or,
// where it cannot, says so once in it and in the feed.
func (m *Members) handleConflict(ctx context.Context, ns, repo, key string, pr conflictPR) {
	what, err := m.repairConflict(ctx, ns, repo, pr)
	switch {
	case err == nil:
		logRepair(key, what)
		m.recordConflict(ctx, ns, repo, pr.Number, "ok", what, "")
	case errors.Is(err, errUnresolved):
		m.Gitea.Git.Comment(ctx, ns, repo, int64(pr.Number),
			fmt.Sprintf("%s has moved on (now %.12s) and this change conflicts with it in %s, so it was not brought up to date. Ask the agent that proposed it to make it again on %s, or resolve it in a checkout: merge %s into %s.",
				pr.Base, pr.BaseSHA, what, pr.Base, pr.Base, pr.Head))
		logRepair(key, "conflicts with "+pr.Base+" in "+what+"; said so in it")
		m.recordConflict(ctx, ns, repo, pr.Number, "failed", fmt.Sprintf("%s conflicts with %s", key, pr.Base), "in "+what)
	default:
		logRepair(key, "cannot repair its conflict: "+err.Error())
	}
}
