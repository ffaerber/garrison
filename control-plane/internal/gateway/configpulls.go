package gateway

import (
	"context"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/textcut"
	"strings"
)

// What the agents' evals need of the config repos' pull requests (the
// check garrison/evals, internal/evalcheck): garrison/config's, and each
// unit's config: the open ones, the repo's files at a commit, their
// statuses and comments. As the admin.

// ConfigPull is an open pull request of a config repo.
type ConfigPull struct {
	Number  int
	Title   string
	HeadSHA string
	BaseSHA string
	BaseRef string
}

// ConfigPulls are the open pull requests of org's config repo.
func (g *Git) ConfigPulls(ctx context.Context, org string) ([]ConfigPull, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	prs, err := g.Git.Changes(ctx, org, ConfigRepo, gitserver.ChangeQuery{})
	if err != nil {
		return nil, err
	}
	out := make([]ConfigPull, 0, len(prs))
	for _, p := range prs {
		out = append(out, ConfigPull{Number: int(p.Number), Title: p.Title, HeadSHA: p.HeadSHA, BaseSHA: p.BaseSHA, BaseRef: p.Base})
	}
	return out, nil
}

// MaxConfigFile is the largest file ConfigFilesAt reads; larger ones are
// left out (a skill's pictures, say), as no agent's prompt holds them.
const MaxConfigFile = 512 << 10

// ConfigFilesAt are the files of org's config repo at ref, by path. A
// unit's secrets/ are left out: they are encrypted, and no eval needs them.
func (g *Git) ConfigFilesAt(ctx context.Context, org, ref string) (map[string]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	tree, err := g.Git.Tree(ctx, org, ConfigRepo, ref)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range tree {
		if e.Type != "file" || e.Size > MaxConfigFile || (org != PlatformUnit && strings.HasPrefix(e.Path, "secrets/")) {
			continue
		}
		body, err := g.Git.Read(ctx, org, ConfigRepo, e.Path, ref)
		if err != nil {
			return nil, fmt.Errorf("%s at %s: %w", e.Path, ref, err)
		}
		out[e.Path] = string(body)
	}
	return out, nil
}

// CommitStatus is the state of a commit's status context in a repo; "" if
// it has none.
func (g *Git) CommitStatus(ctx context.Context, org, repo, sha, context string) (string, error) {
	checks, err := g.Git.Checks(ctx, org, repo, sha)
	if err != nil {
		return "", err
	}
	for _, c := range checks {
		if c.Context == context {
			return c.State, nil
		}
	}
	return "", nil
}

// SetStatus sets a commit's status context: state pending, success,
// warning, failure or error, with a line of description.
func (g *Git) SetStatus(ctx context.Context, org, repo, sha, context, state, description string) error {
	if len(description) > 250 {
		description = textcut.To(description, 250)
	}
	// A warning lets the change go, as a success that says so.
	if state == "warning" {
		state, description = gitserver.Success, "warning: "+description
		if len(description) > 250 {
			description = textcut.To(description, 250)
		}
	}
	return g.Git.SetCheck(ctx, org, repo, sha, gitserver.CheckIn{Context: context, State: state, Description: description})
}

// CommentOn comments on a change, as the platform.
func (g *Git) CommentOn(ctx context.Context, org, repo string, number int, body string) error {
	_, err := g.Git.Comment(ctx, org, repo, int64(number), strings.TrimSpace(body))
	return err
}
