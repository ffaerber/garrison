package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// DomainsFile is a unit config's file of the domains of its own, bought
// somewhere else, and what each stands for (docs/domains.md).
const DomainsFile = "domains.yaml"

// Domains is domains.yaml.
type Domains struct {
	Domains []OwnDomain `yaml:"domains"`
}

// OwnDomain is a domain of the unit's own. With App it is that app's: its
// page answers at the domain, and its other public services below it
// (api.<domain>). Without, it stands for the unit: the app web answers at
// the domain and every other address of the unit below it, as at
// <unit>.<the installation's domain>. Only main environments get one.
type OwnDomain struct {
	Domain string `yaml:"domain"`
	App    string `yaml:"app,omitempty"`
}

var (
	ownDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)
	ownApp    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
)

// longestDomain leaves room for a service's name before it: a certificate's
// first name has at most 64 characters.
const longestDomain = 50

// ParseDomains reads domains.yaml and checks it, except for what only the
// installation knows (Clash).
func ParseDomains(data []byte) (*Domains, error) {
	var d Domains
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("not a list of domains: %w", err)
	}
	var why []error
	for i, o := range d.Domains {
		at := fmt.Sprintf("domains[%d]", i)
		switch {
		case !ownDomain.MatchString(o.Domain):
			why = append(why, fmt.Errorf("%s: %q is not a domain like freshdry.example: small letters, without https:// or a path", at, o.Domain))
		case len(o.Domain) > longestDomain:
			why = append(why, fmt.Errorf("%s: %s is longer than %d characters", at, o.Domain, longestDomain))
		case strings.HasSuffix(o.Domain, ".local"):
			why = append(why, fmt.Errorf("%s: %s: names in .local are looked up on the home's network, not in DNS", at, o.Domain))
		}
		if o.App != "" && !ownApp.MatchString(o.App) {
			why = append(why, fmt.Errorf("%s: app is the name of one of the unit's stacks, or left out for the whole unit", at))
		}
		for _, other := range d.Domains[:i] {
			if Within(o.Domain, other.Domain) || Within(other.Domain, o.Domain) {
				why = append(why, fmt.Errorf("%s: %s and %s overlap; one is enough, as names below a domain belong to it", at, other.Domain, o.Domain))
			}
		}
	}
	return &d, errors.Join(why...)
}

// Within tells whether name is domain or a name below it.
func Within(name, domain string) bool {
	return name == domain || strings.HasSuffix(name, "."+domain)
}

// Clash says why domain cannot be unit's: it overlaps the installation's
// own or one of another unit's (by unit, those of domains.yaml on main); ""
// if it can.
func Clash(domain, unit, installation string, taken map[string][]string) string {
	if Within(domain, installation) || Within(installation, domain) {
		return fmt.Sprintf("%s overlaps %s, Garrison's own domain, whose addresses follow from the units' names", domain, installation)
	}
	for other, theirs := range taken {
		if other == unit {
			continue
		}
		if slices.ContainsFunc(theirs, func(t string) bool { return Within(domain, t) || Within(t, domain) }) {
			return domain + " belongs to another unit already"
		}
	}
	return ""
}

// Hosts are the full hostnames a public service of s has below the unit's
// own domains, in the order of the file; none for an internal service, or
// outside main. The first is the one to show.
func (d *Domains) Hosts(s *Stack, env, service string) []string {
	if d == nil || env != MainEnvironment {
		return nil
	}
	h := s.ServiceHostname(env, service)
	if h == "" {
		return nil
	}
	label, _, _ := strings.Cut(h, ".")
	var out []string
	for _, o := range d.Domains {
		switch {
		case o.App == "" && label == WebApp, o.App == s.Name && service == s.Entrypoint:
			out = append(out, o.Domain)
		case o.App == "" || o.App == s.Name:
			out = append(out, label+"."+o.Domain)
		}
	}
	return out
}

// Only are the domains that keep tells to keep, e.g. those that lead here.
func (d *Domains) Only(keep func(OwnDomain) bool) *Domains {
	if d == nil {
		return nil
	}
	out := &Domains{}
	for _, o := range d.Domains {
		if keep(o) {
			out.Domains = append(out.Domains, o)
		}
	}
	return out
}
