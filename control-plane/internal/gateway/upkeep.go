package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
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
	for page := 1; page <= 20; page++ {
		var list []struct {
			Name string `json:"name"`
		}
		if _, err := f.g.do(ctx, "", http.MethodGet, fmt.Sprintf("/orgs/%s/repos?limit=50&page=%d", f.ns, page), nil, &list); err != nil {
			return nil, err
		}
		for _, r := range list {
			names = append(names, r.Name)
		}
		if len(list) < 50 {
			break
		}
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
	var out string
	status, err := f.g.do(ctx, "", http.MethodGet, fmt.Sprintf("/repos/%s/%s/raw/%s?ref=main", f.ns, url.PathEscape(repo), escapePath(path)), nil, &out)
	missing := status == http.StatusNotFound
	if err != nil && !missing {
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
