package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

func TestProposeDomain(t *testing.T) {
	env, g := newGit(t)
	env.Unit("shop", []string{"dave"}, []string{"erin"})
	env.Repo("shop", "config", map[string]string{"members.yaml": "admins: [dave]\nmembers: [erin]\n"})
	env.Unit("lab", []string{"dave"}, nil)
	env.Repo("lab", "config", map[string]string{"members.yaml": "admins: [dave]\n", "domains.yaml": "# Ours.\ndomains:\n  - domain: lab.example\n    app: web\n"})
	ctx := context.Background()
	propose := func(as, unit, domain, app string, drop bool) (string, string) {
		t.Helper()
		c, err := g.ProposeDomain(ctx, as, unit, domain, app, drop)
		if err != nil {
			t.Fatal(err)
		}
		ch := env.Get(unit, "config", int64(c.Number))
		if ch.Author != as {
			t.Errorf("by %s, not %s", ch.Author, as)
		}
		return ch.Title, env.Read(unit, "config", "domains.yaml", ch.Head)
	}

	// A unit without the file gets one, by any of its people.
	title, file := propose("erin", "shop", "freshdry.example", "web", false)
	if d, err := stack.ParseDomains([]byte(file)); err != nil || len(d.Domains) != 1 || d.Domains[0] != (stack.OwnDomain{Domain: "freshdry.example", App: "web"}) || title != "Use freshdry.example for the app web" {
		t.Errorf("%q:\n%s", title, file)
	}
	// Now for the whole unit; the file's comment stays.
	title, file = propose("dave", "lab", "lab.example", "", false)
	if !strings.HasPrefix(file, "# Ours.\n") || strings.Contains(file, "app:") || title != "Use lab.example for the unit lab" {
		t.Errorf("%q:\n%s", title, file)
	}
	title, file = propose("dave", "lab", "lab.example", "", true)
	if d, err := stack.ParseDomains([]byte(file)); err != nil || len(d.Domains) != 0 || title != "Give up the domain lab.example" {
		t.Errorf("%q:\n%s", title, file)
	}
	for _, c := range []struct {
		unit, domain, app string
		drop              bool
	}{
		{"lab", "lab.example", "web", false},        // so already
		{"lab", "www.lab.example", "", false},       // below one of its own
		{"lab", "https://x.example", "", false},     // an address
		{"lab", "other.example", "", true},          // not its own
		{"garrison", "garrison.example", "", false}, // the platform's
	} {
		if _, err := g.ProposeDomain(ctx, "dave", c.unit, c.domain, c.app, c.drop); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
