package home

// The units' own domains (docs/domains.md) on the Apps page: what each
// stands for, whether its DNS records lead here, and which to set. The
// page proposes a domain, or giving one up, as a change in the person's
// name; the deployer does the rest once it is merged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitops"
	"garrison/control-plane/internal/health"
	"garrison/control-plane/internal/stack"
)

// Domains is the deployer's list of domains, and the change that asks for
// one.
type Domains interface {
	List(ctx context.Context) ([]gitops.DomainState, error)
	// Propose proposes domain for app of unit ("": the whole unit) as
	// person, or with drop to give it up; it answers the change's number in
	// the unit's config.
	Propose(ctx context.Context, person, unit, domain, app string, drop bool) (int, error)
}

// RemoteDomains reads the list from the deployer.
func RemoteDomains(ctx context.Context, deployer string) (list []gitops.DomainState, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(deployer, "/")+"/domains", nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the deployer answered %s", resp.Status)
	}
	return list, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list)
}

// domainsView is what the page shows: the domains of the units whose apps
// the person sees, and the units they may propose one for.
type domainsView struct {
	Domains []gitops.DomainState `json:"domains"`
	Units   []string             `json:"units"`
}

// ownFirst are an app's hosts with those at a domain of its unit's own
// before the installation's, which lead there.
func (s *Server) ownFirst(hosts []string) []string {
	var own, rest []string
	for _, h := range hosts {
		if stack.Within(h, s.Domain) {
			rest = append(rest, h)
		} else {
			own = append(own, h)
		}
	}
	return append(own, rest...)
}

func mayDomain(v events.Visibility, unit string) bool {
	return unit != agents.PlatformUnit && (v.All || v.Members[unit])
}

func (s *Server) apiDomains(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	list, err := s.Domains.List(r.Context())
	var apps []health.App
	if err == nil {
		apps, err = s.Apps.Apps(r.Context())
	}
	if err != nil {
		log.Printf("home: api domains: %v", err)
		apiError(w, http.StatusServiceUnavailable, "the list of domains cannot be read right now")
		return
	}
	out := domainsView{Domains: []gitops.DomainState{}, Units: []string{}}
	for _, d := range list {
		if SeesApp(v, d.Unit) {
			out.Domains = append(out.Domains, d)
		}
	}
	for _, a := range apps {
		if mayDomain(v, a.Unit) && !slices.Contains(out.Units, a.Unit) {
			out.Units = append(out.Units, a.Unit)
		}
	}
	writeJSON(w, out)
}

// typed is a domain as people type or paste it: https://FreshDry.example/.
var typed = regexp.MustCompile(`^(?:https?://)?([^/\s]+?)\.?/?$`)

// proposeDomain proposes what the person asks for, once it can be: the
// app is there, and the domain is nobody else's.
func (s *Server) proposeDomain(ctx context.Context, v events.Visibility, unit, domain, app string, drop bool) (int, error) {
	if !mayDomain(v, unit) {
		return 0, refusal{http.StatusForbidden, "Only the people of a unit, and root admins, give it a domain."}
	}
	if m := typed.FindStringSubmatch(strings.ToLower(strings.TrimSpace(domain))); m != nil {
		domain = m[1]
	}
	if !drop {
		if _, err := stack.ParseDomains([]byte(fmt.Sprintf("domains: [{ domain: %q }]", domain))); err != nil {
			return 0, refusal{http.StatusBadRequest, fmt.Sprintf("%q is not a domain Garrison can use: write it like freshdry.example, at most 50 characters.", domain)}
		}
		list, err := s.Domains.List(ctx)
		if err != nil {
			return 0, err
		}
		taken := map[string][]string{}
		for _, d := range list {
			if d.State != gitops.DomainRefused {
				taken[d.Unit] = append(taken[d.Unit], d.Domain)
			}
		}
		if why := stack.Clash(domain, unit, s.Domain, taken); why != "" {
			return 0, refusal{http.StatusBadRequest, why + "."}
		}
		apps, err := s.Apps.Apps(ctx)
		if err != nil {
			return 0, err
		}
		if app != "" && !slices.ContainsFunc(apps, func(a health.App) bool {
			return a.Unit == unit && a.App == app && a.Environment == stack.MainEnvironment && len(a.Hosts) > 0
		}) {
			return 0, refusal{http.StatusBadRequest, fmt.Sprintf("%s has no app %s with an address.", unit, app)}
		}
	}
	n, err := s.Domains.Propose(ctx, v.Person, unit, domain, app, drop)
	if errors.Is(err, gateway.ErrInvalid) {
		return 0, refusal{http.StatusBadRequest, strings.TrimPrefix(err.Error(), gateway.ErrInvalid.Error()+": ") + "."}
	}
	return n, err
}

// apiProposeDomain answers POST /v1/domains, and DELETE
// /v1/domains/{unit}/{domain}, with the change.
func (s *Server) apiProposeDomain(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	in := struct {
		Unit   string `json:"unit"`
		Domain string `json:"domain"`
		App    string `json:"app"`
	}{Unit: r.PathValue("unit"), Domain: r.PathValue("domain")}
	drop := r.Method == http.MethodDelete
	if !drop && !readJSON(w, r, 4<<10, &in) {
		return
	}
	n, err := s.proposeDomain(r.Context(), v, in.Unit, in.Domain, in.App, drop)
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]any{"change": n, "unit": in.Unit, "repo": "config"})
}
