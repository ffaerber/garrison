package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

// keepCurrent brings the open pull requests of proposals (branches change/
// and agent/) up to date with their base branch when it has moved: Gitea
// merges the base into the branch, as the pull request's author. Where they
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
		var prs []struct {
			Number    int    `json:"number"`
			Title     string `json:"title"`
			Body      string `json:"body"`
			MergeBase string `json:"merge_base"`
			Mergeable bool   `json:"mergeable"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
			Base struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"base"`
			Head struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/pulls?state=open&limit=50", ns, r.Name), nil, &prs); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, pr := range prs {
			// Merged in fact, but not recorded (Gitea's "try again later"
			// after it merged): it can never be merged again.
			if pr.Head.SHA != "" && pr.MergeBase == pr.Head.SHA && pr.Base.SHA != pr.Head.SHA {
				key := fmt.Sprintf("%s/%s#%d landed", ns, r.Name, pr.Number)
				if m.current[key] != pr.Base.SHA {
					m.current[key] = pr.Base.SHA
					if done, err := g.finishLanded(ctx, ns, r.Name, pr.Number); err != nil {
						logRepair(key, "cannot record its merge: "+err.Error())
					} else if done != "" {
						logRepair(key, done)
						m.recordConflict(ctx, ns, r.Name, pr.Number, "ok", done, "")
					}
				}
				continue
			}
			if !strings.HasPrefix(pr.Head.Ref, ChangeBranch) && !strings.HasPrefix(pr.Head.Ref, "agent/") && !strings.HasPrefix(pr.Head.Ref, PublicBranch) {
				continue
			}
			if pr.MergeBase == "" || pr.Base.SHA == "" || pr.MergeBase == pr.Base.SHA {
				continue // up to date
			}
			key := fmt.Sprintf("%s/%s#%d", ns, r.Name, pr.Number)
			state := pr.Head.SHA + " " + pr.Base.SHA
			if m.current[key] == state {
				continue // tried already, for these commits
			}
			c := conflictPR{Number: pr.Number, Title: pr.Title, Body: pr.Body, Author: pr.User.Login, Head: pr.Head.Ref, HeadSHA: pr.Head.SHA,
				Base: pr.Base.Ref, BaseSHA: pr.Base.SHA, MergeBase: pr.MergeBase}
			if pr.Mergeable {
				// The same change merged meanwhile by another pull request
				// does not conflict (both add the same): nothing is left
				// to do, and it is closed, saying so.
				m.current[key] = state
				if done, err := m.closeIfDone(ctx, ns, r.Name, c); err != nil {
					logRepair(key, "cannot tell whether it is on "+pr.Base.Ref+" already: "+err.Error())
				} else if done != "" {
					logRepair(key, done)
					m.recordConflict(ctx, ns, r.Name, pr.Number, "ok", done, "")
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
			path := fmt.Sprintf("/repos/%s/%s/pulls/%d", ns, r.Name, pr.Number)
			status, err := g.do(ctx, pr.User.Login, http.MethodPost, path+"/update?style=merge", nil, nil)
			switch {
			case err == nil:
				log.Printf("changes: brought %s up to date with %s", key, pr.Base.Ref)
			case status == http.StatusConflict || (!pr.Mergeable && status >= 400 && status < 500 && !errors.Is(err, ErrForbidden)):
				m.handleConflict(ctx, ns, r.Name, key, c)
			default:
				log.Printf("changes: cannot bring %s up to date as %s: %v", key, pr.User.Login, err)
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
		m.Gitea.do(ctx, "", http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", ns, repo, pr.Number), map[string]string{
			"body": fmt.Sprintf("%s has moved on (now %.12s) and this change conflicts with it in %s, so it was not brought up to date. Ask the agent that proposed it to make it again on %s, or resolve it in a checkout: merge %s into %s.",
				pr.Base, pr.BaseSHA, what, pr.Base, pr.Base, pr.Head),
		}, nil)
		logRepair(key, "conflicts with "+pr.Base+" in "+what+"; said so in it")
		m.recordConflict(ctx, ns, repo, pr.Number, "failed", fmt.Sprintf("%s conflicts with %s", key, pr.Base), "in "+what)
	default:
		logRepair(key, "cannot repair its conflict: "+err.Error())
	}
}
