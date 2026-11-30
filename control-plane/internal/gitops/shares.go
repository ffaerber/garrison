package gitops

import (
	"context"
	"io"
	"net/http"
	"sort"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
)

// publishesOf is unit's publishes.yaml on main, read once per sync into
// cache; none if it has none or it cannot be read, so nothing is shared.
func (c *Config) publishesOf(ctx context.Context, unit string, cache map[string][]agents.Publish) []agents.Publish {
	if ps, ok := cache[unit]; ok {
		return ps
	}
	var ps []agents.Publish
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.giteaURL()+"/api/v1/repos/"+unit+"/config/raw/"+agents.PublishesFile+"?ref=main", nil)
	if err == nil {
		req.SetBasicAuth(c.User, c.password)
		if resp, err := c.HTTP.Do(req); err == nil {
			if resp.StatusCode == http.StatusOK {
				if data, err := io.ReadAll(resp.Body); err == nil {
					ps, _ = agents.ParsePublishes(data)
				}
			}
			resp.Body.Close()
		}
	}
	cache[unit] = ps
	return ps
}

// withPublishes is s as its other units' shares allow it: a share that
// its unit no longer (or never) publishes to s's is left out, named in
// dropped; one it publishes read-only is mounted read-only.
func (c *Config) withPublishes(ctx context.Context, s *stack.Stack, cache map[string][]agents.Publish) (_ *stack.Stack, dropped []string) {
	foreign := false
	for _, svc := range s.Services {
		for _, v := range svc.Volumes {
			if owner, _ := v.ShareOf(s.Unit); v.Share != "" && owner != s.Unit {
				foreign = true
			}
		}
	}
	if !foreign {
		return s, nil
	}
	out := *s
	out.Services = make(map[string]stack.Service, len(s.Services))
	for name, svc := range s.Services {
		vols := make(map[string]stack.Volume, len(svc.Volumes))
		for vn, v := range svc.Volumes {
			owner, share := v.ShareOf(s.Unit)
			if v.Share != "" && owner != s.Unit {
				ok, write := agents.PublishesShare(c.publishesOf(ctx, owner, cache), share, s.Unit)
				if !ok {
					if !strings.Contains(strings.Join(dropped, ","), v.Share) {
						dropped = append(dropped, v.Share)
					}
					continue
				}
				if !write {
					v.Readonly = true
				}
			}
			vols[vn] = v
		}
		svc.Volumes = vols
		out.Services[name] = svc
	}
	return &out, dropped
}

// shareSig is what of s's other units' shares it mounts, and how: part of
// its spec, so that a share published or taken back redeploys it.
func shareSig(s *stack.Stack) string {
	var out []string
	for name, svc := range s.Services {
		for vn, v := range svc.Volumes {
			if owner, _ := v.ShareOf(s.Unit); v.Share != "" && owner != s.Unit {
				ro := "rw"
				if v.Readonly {
					ro = "ro"
				}
				out = append(out, name+"/"+vn+"="+v.Share+":"+ro)
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}
