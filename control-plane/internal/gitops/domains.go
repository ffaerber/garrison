package gitops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// The units' own domains (stack.DomainsFile, docs/domains.md). A domain is
// used once its DNS records lead to this machine: only then does an app
// answer there, Traefik ask for a certificate, and the old address lead to
// the new one. The deployer looks every few minutes, and keeps what it saw
// in WorkDir/domains.json, for the app's page.

const (
	lookEvery = 5 * time.Minute
	// lostAfter is how long a domain in use may lead elsewhere, or nowhere,
	// before its apps go back to their own addresses: name servers restart.
	lostAfter = time.Hour
	lookFor   = 5 * time.Second // the longest a sync waits for one domain
)

// What a domain's records say.
const (
	DomainRight     = "right"     // they lead here
	DomainMissing   = "missing"   // there is none
	DomainElsewhere = "elsewhere" // they lead somewhere else
	DomainUnknown   = "unknown"   // no name server answered
	DomainRefused   = "refused"   // the unit cannot have it, or its app is not there
)

// Record is a DNS record a person sets where they bought the domain.
type Record struct {
	Name string `json:"name"`
	Type string `json:"type"` // CNAME or A
	To   string `json:"to"`
}

// DomainState is a unit's own domain as the deployer last saw it.
type DomainState struct {
	Domain  string    `json:"domain"`
	Unit    string    `json:"unit"`
	App     string    `json:"app,omitempty"`
	State   string    `json:"state"`
	Detail  string    `json:"detail"` // in plain words
	Records []Record  `json:"records,omitempty"`
	Live    bool      `json:"live"` // its apps answer there
	Looked  time.Time `json:"looked"`
	Right   time.Time `json:"right"` // when its records last led here
}

// domainStates are kept in memory, and in the file for the next start.
type domainStates struct {
	mu     sync.Mutex
	loaded bool
	by     map[string]DomainState // by domain
}

func (c *Config) domainsFile() string { return filepath.Join(c.WorkDir, "domains.json") }

// domainList are the domains' states, sorted.
func (c *Config) domainList() []DomainState {
	c.domains.mu.Lock()
	defer c.domains.mu.Unlock()
	c.loadDomains()
	out := []DomainState{}
	for _, d := range c.domains.by {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b DomainState) int { return strings.Compare(a.Domain, b.Domain) })
	return out
}

func (c *Config) loadDomains() {
	if c.domains.loaded {
		return
	}
	c.domains.loaded, c.domains.by = true, map[string]DomainState{}
	data, err := os.ReadFile(c.domainsFile())
	if errors.Is(err, os.ErrNotExist) || len(data) == 0 {
		return
	}
	var list []DomainState
	if err == nil {
		err = json.Unmarshal(data, &list)
	}
	if err != nil {
		log.Printf("domains: %v", err)
	}
	for _, d := range list {
		c.domains.by[d.Domain] = d
	}
}

func (c *Config) saveDomains() {
	data, err := json.MarshalIndent(c.domainList(), "", "  ")
	if err == nil {
		err = durable.Write(c.domainsFile(), append(data, '\n'), 0o644)
	}
	if err != nil {
		log.Printf("domains: %v", err)
	}
}

// DomainsHandler serves the domains' states as JSON, for the app's page.
func (c *Config) DomainsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(c.domainList())
	})
}

// ownDomains are the domains of unit, as domains.yaml in config's checkout
// in cfgDir says, that lead here. Each is the unit's that named it first. A
// file that cannot be read keeps what is in use.
func (c *Config) ownDomains(ctx context.Context, unit, cfgDir string, now time.Time) (*stack.Domains, error) {
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.DomainsFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c.liveDomains(unit), err
	}
	d, err := stack.ParseDomains(data)
	if err != nil {
		return c.liveDomains(unit), fmt.Errorf("%s/config/%s: %w", unit, stack.DomainsFile, err)
	}
	c.domains.mu.Lock()
	c.loadDomains()
	was := map[string]DomainState{}
	taken := map[string][]string{}
	for _, s := range c.domains.by {
		was[s.Domain] = s
		if s.State != DomainRefused {
			taken[s.Unit] = append(taken[s.Unit], s.Domain)
		}
	}
	c.domains.mu.Unlock()

	changed := false
	set := func(s DomainState) {
		c.domains.mu.Lock()
		c.domains.by[s.Domain] = s
		c.domains.mu.Unlock()
		changed = true
	}
	for _, o := range d.Domains {
		old, had := was[o.Domain]
		if why := stack.Clash(o.Domain, unit, c.Domain, taken); why != "" {
			// Another unit's stays that unit's in the list.
			if !had || old.Unit == unit {
				if !had || old.State != DomainRefused || old.Detail != why {
					set(DomainState{Domain: o.Domain, Unit: unit, App: o.App, State: DomainRefused, Detail: why, Looked: now})
				}
			} else {
				log.Printf("domains: %s: %s", unit, why)
			}
			continue
		}
		same := had && old.Unit == unit && old.App == o.App && old.State != DomainRefused
		if same && now.Sub(old.Looked) < lookEvery {
			continue
		}
		s := DomainState{Domain: o.Domain, Unit: unit, App: o.App, Looked: now}
		if same {
			s.Live, s.Right = old.Live, old.Right
		}
		names, why := domainNames(cfgDir, unit, o)
		if why != "" {
			s.State, s.Detail, s.Live = DomainRefused, why, false
			set(s)
			continue
		}
		c.lookUp(ctx, &s, names)
		switch {
		case s.State == DomainRight:
			s.Live, s.Right = true, now
		case s.State != DomainUnknown && now.Sub(s.Right) >= lostAfter:
			s.Live = false
		}
		if s.Live != (same && old.Live) {
			c.tellDomain(ctx, s)
		}
		set(s)
	}
	for _, s := range was {
		if s.Unit == unit && !slices.ContainsFunc(d.Domains, func(o stack.OwnDomain) bool { return o.Domain == s.Domain }) {
			c.domains.mu.Lock()
			delete(c.domains.by, s.Domain)
			c.domains.mu.Unlock()
			changed = true
		}
	}
	if changed {
		c.saveDomains()
	}
	live := c.liveDomains(unit)
	return d.Only(func(o stack.OwnDomain) bool {
		return live != nil && slices.Contains(live.Domains, o)
	}), nil
}

// liveDomains are those of unit in use.
func (c *Config) liveDomains(unit string) *stack.Domains {
	var out stack.Domains
	for _, s := range c.domainList() {
		if s.Unit == unit && s.Live {
			out.Domains = append(out.Domains, stack.OwnDomain{Domain: s.Domain, App: s.App})
		}
	}
	return &out
}

// ownHosts are the addresses s has below own, as one text; "" for none.
func ownHosts(own *stack.Domains, s *stack.Stack) string {
	var out []string
	for _, svc := range s.ServiceNames() {
		for _, h := range own.Hosts(s, stack.MainEnvironment, svc) {
			out = append(out, svc+"="+h)
		}
	}
	return strings.Join(out, ",")
}

func (c *Config) tellDomain(ctx context.Context, s DomainState) {
	title, status := fmt.Sprintf("%s leads here: its apps answer there now", s.Domain), events.StatusOK
	if !s.Live {
		title, status = fmt.Sprintf("%s no longer leads here: its apps are at their old addresses again", s.Domain), events.StatusFailed
	}
	c.record(ctx, events.Event{Kind: events.KindDeploy, Status: status, Unit: s.Unit, Title: title, Detail: s.Detail,
		Key: fmt.Sprintf("domain:%s:%t:%d", s.Domain, s.Live, s.Looked.Unix())})
}

// domainNames are the names below a domain that must lead here: itself, and
// for a unit every name below it, else those of the app's other public
// services. why says what is wrong, e.g. no such app.
func domainNames(cfgDir, unit string, o stack.OwnDomain) (names []string, why string) {
	names = []string{o.Domain}
	if o.App == "" {
		return append(names, "*."+o.Domain), ""
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, stack.Dir, o.App+".yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Sprintf("%s has no app called %s", unit, o.App)
	}
	var s *stack.Stack
	if err == nil {
		s, err = stack.ParseIn(data, unit, o.App)
	}
	if err != nil {
		return nil, fmt.Sprintf("the app %s cannot be read: %v", o.App, err)
	}
	one := &stack.Domains{Domains: []stack.OwnDomain{o}}
	for _, svc := range s.ServiceNames() {
		for _, h := range one.Hosts(s, stack.MainEnvironment, svc) {
			if !slices.Contains(names, h) {
				names = append(names, h)
			}
		}
	}
	return names, ""
}

// Resolver looks names up in DNS; net.Resolver is one.
type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// DNSAt asks the name servers (host:port), one after another as Go does,
// and not the cluster's: that one leads every name of the installation to
// Traefik inside, whatever the world sees.
func DNSAt(servers []string) Resolver {
	var mu sync.Mutex
	next := 0
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		mu.Lock()
		at := servers[next%len(servers)]
		next++
		mu.Unlock()
		var d net.Dialer
		return d.DialContext(ctx, network, at)
	}}
}

// lookUp compares where names lead with where the installation's own domain
// does, and says it in s, with the records to set.
func (c *Config) lookUp(ctx context.Context, s *DomainState, names []string) {
	home := c.Domain
	if c.DNS == nil {
		s.State, s.Detail = DomainUnknown, "The deployer has no name server to ask."
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	here, err := c.addresses(ctx, home)
	if err != nil {
		s.State, s.Detail = DomainUnknown, fmt.Sprintf("Where %s leads could not be looked up: %v", home, err)
		return
	}
	for _, n := range names {
		if n == s.Domain {
			// A domain itself cannot be a CNAME.
			for _, a := range here {
				t := "A"
				if strings.Contains(a, ":") {
					t = "AAAA"
				}
				s.Records = append(s.Records, Record{n, t, a})
			}
			continue
		}
		s.Records = append(s.Records, Record{n, "CNAME", s.Domain})
	}
	if len(here) == 0 {
		s.State, s.Detail = DomainMissing, fmt.Sprintf("%s itself has no address on the internet, so no domain can lead here yet.", home)
		return
	}
	for _, n := range names {
		ask := n
		if rest, any := strings.CutPrefix(n, "*."); any {
			b := make([]byte, 4)
			rand.Read(b)
			ask = "garrison-" + hex.EncodeToString(b) + "." + rest // no cached answer, and nobody's own record
		}
		got, err := c.addresses(ctx, ask)
		switch {
		case err != nil:
			s.State, s.Detail = DomainUnknown, fmt.Sprintf("%s could not be looked up: %v", n, err)
			return
		case len(got) == 0:
			s.State, s.Detail = DomainMissing, fmt.Sprintf("There is no record for %s yet. A new one can take some hours to be seen.", n)
			return
		case slices.ContainsFunc(got, func(a string) bool { return !slices.Contains(here, a) }):
			// All of them: a visitor, and Let's Encrypt, may take any.
			s.State, s.Detail = DomainElsewhere, fmt.Sprintf("%s leads to %s, not only to %s, where Garrison is.", n, strings.Join(got, ", "), strings.Join(here, ", "))
			return
		}
	}
	s.State, s.Detail = DomainRight, "Its records lead here."
}

// addresses are where name leads, sorted; none if there is no record.
func (c *Config) addresses(ctx context.Context, name string) ([]string, error) {
	got, err := c.DNS.LookupHost(ctx, name+".")
	var none *net.DNSError
	if errors.As(err, &none) && none.IsNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	slices.Sort(got)
	return slices.Compact(got), nil
}
