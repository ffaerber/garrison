package gateway

// Who pushed to a branch. A change names only who opened it; anyone who
// may write to the repo can push more onto its branch. The Git server
// records, for each branch, everyone who pushed to it since it was made.

import (
	"context"
	"maps"
	"slices"
)

// Pushers tells who pushed to each branch of a repo since the branch was
// made, as the platform sees it.
func (g *Gitea) Pushers(ctx context.Context, org, repo string) (map[string][]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	r, err := g.Git.Repo(ctx, org, repo)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(r.Pushers))
	for _, b := range slices.Sorted(maps.Keys(r.Pushers)) {
		out[b] = slices.Clone(r.Pushers[b])
	}
	return out, nil
}
