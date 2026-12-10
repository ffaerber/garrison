package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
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
func (g *Gitea) ConfigPulls(ctx context.Context, org string) ([]ConfigPull, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	var prs []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Head   struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"base"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/pulls?state=open&limit=50", org, ConfigRepo), nil, &prs); err != nil {
		return nil, err
	}
	out := make([]ConfigPull, 0, len(prs))
	for _, p := range prs {
		out = append(out, ConfigPull{Number: p.Number, Title: p.Title, HeadSHA: p.Head.SHA, BaseSHA: p.Base.SHA, BaseRef: p.Base.Ref})
	}
	return out, nil
}

// MaxConfigFile is the largest file ConfigFilesAt reads; larger ones are
// left out (a skill's pictures, say), as no agent's prompt holds them.
const MaxConfigFile = 512 << 10

// ConfigFilesAt are the files of org's config repo at ref, by path. A
// unit's secrets/ are left out: they are encrypted, and no eval needs them.
func (g *Gitea) ConfigFilesAt(ctx context.Context, org, ref string) (map[string]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Size int    `json:"size"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/git/trees/%s?recursive=true&per_page=10000", org, ConfigRepo, url.PathEscape(ref)), nil, &tree); err != nil {
		return nil, err
	}
	if tree.Truncated {
		return nil, fmt.Errorf("%s/config at %s has too many files to read", org, ref)
	}
	out := map[string]string{}
	for _, e := range tree.Tree {
		if e.Type != "blob" || e.Size > MaxConfigFile || (org != PlatformUnit && strings.HasPrefix(e.Path, "secrets/")) {
			continue
		}
		var body string
		if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/raw/%s?ref=%s", org, ConfigRepo, escapePath(e.Path), url.QueryEscape(ref)), nil, &body); err != nil {
			return nil, fmt.Errorf("%s at %s: %w", e.Path, ref, err)
		}
		out[e.Path] = body
	}
	return out, nil
}

// CommitStatus is the state of a commit's status context in a repo; "" if
// it has none.
func (g *Gitea) CommitStatus(ctx context.Context, org, repo, sha, context string) (string, error) {
	var st struct {
		Statuses []struct {
			Context string `json:"context"`
			Status  string `json:"status"`
		} `json:"statuses"`
	}
	if _, err := g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/commits/%s/status", org, repo, url.PathEscape(sha)), nil, &st); err != nil {
		return "", err
	}
	for _, s := range st.Statuses {
		if s.Context == context {
			return s.Status, nil
		}
	}
	return "", nil
}

// SetStatus sets a commit's status context: state pending, success,
// warning, failure or error, with a line of description.
func (g *Gitea) SetStatus(ctx context.Context, org, repo, sha, context, state, description string) error {
	if len(description) > 250 {
		description = description[:250]
	}
	_, err := g.do(ctx, "", http.MethodPost, fmt.Sprintf("/repos/%s/%s/statuses/%s", org, repo, url.PathEscape(sha)), map[string]string{
		"state": state, "context": context, "description": description,
	}, nil)
	return err
}

// CommentOn comments on a pull request, as the admin.
func (g *Gitea) CommentOn(ctx context.Context, org, repo string, number int, body string) error {
	_, err := g.do(ctx, "", http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", org, repo, number), map[string]string{"body": strings.TrimSpace(body)}, nil)
	return err
}
