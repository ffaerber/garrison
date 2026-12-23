package gateway

import (
	"context"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
)

// A unit's config files also read its other repos (agents.RepoFiles), for
// their upkeep.yaml: the routines and grants of a unit include what its
// repos ask for. Agents are read on many calls, so the list of repos and
// those files are kept for a minute.

const upkeepCacheFor = time.Minute

type upkeepCache struct {
	mu    sync.Mutex
	repos map[string]cachedRepos    // by unit
	files map[string]cachedRepoFile // by unit/repo/path
}

type cachedRepos struct {
	at   time.Time
	list []string
}

type cachedRepoFile struct {
	at      time.Time
	content string
	missing bool
}

var upkeepFiles = &upkeepCache{repos: map[string]cachedRepos{}, files: map[string]cachedRepoFile{}}

func (f configFiles) Unit() string { return f.ns }

// Owner is whom garrison's upkeep is for, as it has no members.yaml: the
// first root admin, the platform's own account aside. "" for other units.
func (f configFiles) Owner(ctx context.Context) (string, error) {
	if f.ns != PlatformUnit {
		return "", nil
	}
	list, err := f.g.Git.Accounts(ctx)
	if err != nil {
		return "", err
	}
	var first gitserver.Account
	for _, a := range list {
		if a.Root && !a.Locked && a.Kind == gitserver.KindPerson && a.Name != f.g.User && (first.Name == "" || a.Created.Before(first.Created)) {
			first = a
		}
	}
	return first.Name, nil
}

// Repos lists the unit's repos.
func (f configFiles) Repos(ctx context.Context) ([]string, error) {
	c := upkeepFiles
	c.mu.Lock()
	if r, ok := c.repos[f.ns]; ok && time.Since(r.at) < upkeepCacheFor {
		c.mu.Unlock()
		return r.list, nil
	}
	c.mu.Unlock()
	var names []string
	list, err := f.g.Git.Repos(ctx, f.ns)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		names = append(names, r.Name)
	}
	c.mu.Lock()
	c.repos[f.ns] = cachedRepos{at: time.Now(), list: names}
	c.mu.Unlock()
	return names, nil
}

// ReadRepo reads a file of one of the unit's repos, on main.
func (f configFiles) ReadRepo(ctx context.Context, repo, path string) (string, error) {
	key := f.ns + "/" + repo + "/" + path
	c := upkeepFiles
	c.mu.Lock()
	if r, ok := c.files[key]; ok && time.Since(r.at) < upkeepCacheFor {
		c.mu.Unlock()
		if r.missing {
			return "", agents.ErrNotExist
		}
		return r.content, nil
	}
	c.mu.Unlock()
	out, found, err := f.g.raw(ctx, "", f.ns, repo, path, "main")
	missing := !found
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.files[key] = cachedRepoFile{at: time.Now(), content: out, missing: missing}
	c.mu.Unlock()
	if missing {
		return "", agents.ErrNotExist
	}
	return out, nil
}
