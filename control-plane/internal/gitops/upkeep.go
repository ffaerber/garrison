package gitops

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
)

// The heartbeat of upkeep (agents.Upkeep): files a repo's upkeep.yaml says
// must stay fresh, watched without an agent. Every few minutes the deployer
// reads each unit's repos' upkeep.yaml and asks Gitea when each such file
// last changed on main; /metrics says how old each is and how old it may
// be, and Prometheus raises UpkeepStale when one is older, which may start
// a task with on_stale. A unit whose config says off: true is left out.

// UpkeepEvery is how often the freshness is read again.
const UpkeepEvery = 5 * time.Minute

// Freshness is one watched file.
type Freshness struct {
	Unit, Repo, File string
	Age, Within      time.Duration
}

type upkeepState struct {
	mu   sync.Mutex
	at   time.Time
	list []Freshness
}

// upkeepDue reads the freshness again if UpkeepEvery has passed.
func (c *Config) upkeepDue(ctx context.Context, now time.Time) {
	c.upkeep.mu.Lock()
	due := now.Sub(c.upkeep.at) >= UpkeepEvery
	if due {
		c.upkeep.at = now
	}
	c.upkeep.mu.Unlock()
	if !due {
		return
	}
	list, err := c.readFreshness(ctx, now)
	if err != nil {
		log.Printf("upkeep: %v", err)
		return
	}
	c.upkeep.mu.Lock()
	c.upkeep.list = list
	c.upkeep.mu.Unlock()
}

func (c *Config) readFreshness(ctx context.Context, now time.Time) ([]Freshness, error) {
	units, err := c.units(ctx)
	if err != nil {
		return nil, err
	}
	var out []Freshness
	for _, ns := range units {
		cfg, err := c.file(ctx, ns, agents.UpkeepFile)
		if err != nil {
			return nil, err
		}
		var unit agents.UnitUpkeep
		if cfg != "" {
			if unit, err = agents.ParseUnitUpkeep([]byte(cfg)); err != nil || unit.Off {
				continue
			}
		}
		repos, err := c.reposOf(ctx, ns)
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			if r.Name == "config" || (len(unit.Repos) > 0 && !contains(unit.Repos, r.Name)) {
				continue
			}
			raw, _, err := agents.ReadRepoUpkeep(func(p string) (string, error) { return c.repoFile(ctx, ns, r.Name, p) })
			if err != nil || raw == "" {
				continue
			}
			u, why := agents.ParseUpkeep([]byte(raw))
			if u == nil || len(why) > 0 {
				continue
			}
			for _, f := range u.Fresh {
				changed, err := c.lastChange(ctx, ns, r.Name, f.File)
				if err != nil {
					log.Printf("upkeep: %s/%s %s: %v", ns, r.Name, f.File, err)
					continue
				}
				age := time.Duration(0)
				if !changed.IsZero() {
					age = now.Sub(changed)
				} else {
					age = f.Within + time.Hour // never there: stale
				}
				out = append(out, Freshness{Unit: ns, Repo: r.Name, File: f.File, Age: age, Within: f.Within})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Unit+"/"+out[i].Repo+"/"+out[i].File < out[j].Unit+"/"+out[j].Repo+"/"+out[j].File
	})
	return out, nil
}

// lastChange is when path last changed on main of ns/repo; zero if never.
func (c *Config) lastChange(ctx context.Context, ns, repo, path string) (time.Time, error) {
	var commits []struct {
		Created time.Time `json:"created"`
		Commit  struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	q := url.Values{"sha": {"main"}, "path": {path}, "limit": {"1"}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/%s/commits?%s", url.PathEscape(ns), url.PathEscape(repo), q.Encode()), &commits); err != nil {
		return time.Time{}, err
	}
	if len(commits) == 0 {
		return time.Time{}, nil
	}
	if d := commits[0].Commit.Committer.Date; !d.IsZero() {
		return d, nil
	}
	return commits[0].Created, nil
}

// repoFile is a file of a repo on main, "" if it does not exist.
func (c *Config) repoFile(ctx context.Context, ns, repo, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/repos/%s/%s/raw/%s?ref=main", c.giteaURL(), url.PathEscape(ns), url.PathEscape(repo), path), nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.User, c.password)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("gitea GET %s/%s/%s: %s", ns, repo, path, resp.Status)
	}
	var b bytes.Buffer
	_, err = b.ReadFrom(resp.Body)
	return b.String(), err
}

// UpkeepMetrics are the watched files' ages and limits, in Prometheus's
// text format, for the deployer's /metrics.
func (c *Config) UpkeepMetrics() string {
	c.upkeep.mu.Lock()
	list := c.upkeep.list
	c.upkeep.mu.Unlock()
	var b strings.Builder
	b.WriteString("# HELP garrison_upkeep_age_seconds How long ago a file a repo's upkeep.yaml keeps fresh changed on main.\n# TYPE garrison_upkeep_age_seconds gauge\n")
	for _, f := range list {
		fmt.Fprintf(&b, "garrison_upkeep_age_seconds{unit=%q,repo=%q,file=%q} %d\n", f.Unit, f.Repo, f.File, int64(f.Age.Seconds()))
	}
	b.WriteString("# HELP garrison_upkeep_within_seconds How old that file may be.\n# TYPE garrison_upkeep_within_seconds gauge\n")
	for _, f := range list {
		fmt.Fprintf(&b, "garrison_upkeep_within_seconds{unit=%q,repo=%q,file=%q} %d\n", f.Unit, f.Repo, f.File, int64(f.Within.Seconds()))
	}
	return b.String()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
