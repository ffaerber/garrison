package gateway

import (
	"context"
	"fmt"
	"slices"

	"garrison/control-plane/internal/gitserver"
)

// What the app's secrets form needs of the Git server (secrets.Gitea), as
// the platform's own account.

// IsAdmin tells whether person is a root admin.
func (g *Gitea) IsAdmin(ctx context.Context, person string) (bool, error) {
	if !userName.MatchString(person) {
		return false, fmt.Errorf("%w: user %q", ErrInvalid, person)
	}
	a, err := g.Git.Account(ctx, person)
	if notFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return a.Root && !a.Locked, nil
}

// Orgs are the names of the organisations person sees.
func (g *Gitea) Orgs(ctx context.Context, person string) ([]string, error) {
	nss, err := g.Units(ctx, person)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(nss))
	for _, ns := range nss {
		out = append(out, ns.Name)
	}
	return out, nil
}

// Files are the names of the files in a directory of a repo's main branch;
// none if it does not exist.
func (g *Gitea) Files(ctx context.Context, org, repo, dir string) ([]string, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	if err := validPath(dir); err != nil || dir == "" {
		return nil, fmt.Errorf("%w: path %q", ErrInvalid, dir)
	}
	f, err := g.Git.File(ctx, org, repo, dir, "main")
	if notFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range f.Entries {
		if e.Type == "file" {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// File is a file of a repo's main branch; "" if it does not exist.
func (g *Gitea) File(ctx context.Context, org, repo, path string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	if err := validPath(path); err != nil || path == "" {
		return "", fmt.Errorf("%w: path %q", ErrInvalid, path)
	}
	data, err := g.Git.Read(ctx, org, repo, path, "main")
	if notFound(err) {
		return "", nil
	}
	return string(data), err
}

// Commit writes files (nil: deletes) to a repo's main branch in one commit
// by the platform's account, naming author as its author. On config, whose
// main takes only approved pull requests, only the platform's account may
// push (see protect): the dashboard writes secrets there for their admins.
func (g *Gitea) Commit(ctx context.Context, org, repo, message, author string, files map[string][]byte) error {
	if err := validOrg(org); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	if !userName.MatchString(author) {
		return fmt.Errorf("%w: user %q", ErrInvalid, author)
	}
	ops, err := g.fileOps(ctx, org, repo, files)
	if err != nil || len(ops) == 0 {
		return err
	}
	_, err = g.Git.Commit(ctx, org, repo, gitserver.CommitIn{Branch: "main", Message: message, Files: ops, Author: author})
	return err
}
