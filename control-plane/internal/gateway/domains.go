package gateway

import (
	"context"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/stack"
)

// ProposeDomain proposes domain in a unit's domains.yaml, for its app or,
// with app "", for the whole unit, as the person as; with drop, it proposes
// to take it out. A pull request on the unit's config, which a person
// decides (agents.PeopleDecide). What cannot be is ErrInvalid.
func (g *Git) ProposeDomain(ctx context.Context, as, unit, domain, app string, drop bool) (Change, error) {
	if unit == PlatformUnit {
		return Change{}, fmt.Errorf("%w: Garrison's own addresses follow from its domain", ErrInvalid)
	}
	// None yet is an empty file; a config the person may not read is
	// refused when they write to it.
	raw, _, err := g.raw(ctx, as, unit, ConfigRepo, stack.DomainsFile, "")
	if err != nil {
		return Change{}, err
	}
	d, err := stack.ParseDomains([]byte(raw))
	if err != nil {
		return Change{}, fmt.Errorf("%w: %s as it is: %v", ErrInvalid, stack.DomainsFile, err)
	}
	i := slices.IndexFunc(d.Domains, func(o stack.OwnDomain) bool { return o.Domain == domain })
	what := "the unit " + unit
	if app != "" {
		what = "the app " + app
	}
	var title, desc string
	switch {
	case drop && i < 0:
		return Change{}, fmt.Errorf("%w: %s has no domain %s", ErrInvalid, unit, domain)
	case drop:
		d.Domains = slices.Delete(d.Domains, i, i+1)
		title = "Give up the domain " + domain
		desc = fmt.Sprintf("%s stops standing for anything of %s. Its apps are at their own addresses again; links to %s no longer work.", domain, unit, domain)
	case i >= 0 && d.Domains[i].App == app:
		return Change{}, fmt.Errorf("%w: %s stands for %s already", ErrInvalid, domain, what)
	case i >= 0:
		d.Domains[i].App = app
	default:
		d.Domains = append(d.Domains, stack.OwnDomain{Domain: domain, App: app})
	}
	if !drop {
		title = fmt.Sprintf("Use %s for %s", domain, what)
		desc = fmt.Sprintf("%s gets the address https://%s once the domain's DNS records lead here; the Apps page lists the records to set. Then the old address leads to the new one. Who may open it stays as it is.", what, domain)
	}
	if d.Domains == nil {
		d.Domains = []stack.OwnDomain{}
	}
	out, err := yaml.Marshal(d)
	if err != nil {
		return Change{}, err
	}
	if _, err := stack.ParseDomains(out); err != nil {
		return Change{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return g.ProposeAs(ctx, as, unit, ConfigRepo, map[string]string{stack.DomainsFile: headComments(raw) + string(out)}, title, desc, "", "")
}
