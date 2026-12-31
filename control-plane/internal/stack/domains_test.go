package stack

import (
	"slices"
	"strings"
	"testing"
)

func TestDomainsFile(t *testing.T) {
	d, err := ParseDomains([]byte("domains:\n  - { domain: freshdry.example, app: shop }\n  - domain: second.example\n"))
	if err != nil || len(d.Domains) != 2 || d.Domains[0].App != "shop" {
		t.Fatalf("%+v, %v", d, err)
	}
	if d, err := ParseDomains(nil); err != nil || len(d.Domains) != 0 {
		t.Errorf("an empty file: %+v, %v", d, err)
	}
	for text, want := range map[string]string{
		"domains: [{ domain: 'https://a.example' }]":                     "not a domain",
		"domains: [{ domain: A.example }]":                               "not a domain",
		"domains: [{ domain: example }]":                                 "not a domain",
		"domains: [{ domain: 192.168.1.4 }]":                             "not a domain",
		"domains: [{ domain: '*.a.example' }]":                           "not a domain",
		"domains: [{ domain: shop.local }]":                              ".local",
		"domains: [{ domain: a.example, app: a/b }]":                     "app is the name",
		"domains: [{ domain: a.example }, { domain: x.a.example }]":      "overlap",
		"domains: [{ domain: a.example, unit: lab }]":                    "field unit not found",
		"domains: [{ domain: " + strings.Repeat("a", 60) + ".example }]": "longer than",
	} {
		if _, err := ParseDomains([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

func TestWhoseDomain(t *testing.T) {
	taken := map[string][]string{"shop": {"freshdry.example"}}
	for _, c := range []struct{ domain, unit, want string }{
		{"freshdry.example", "shop", ""},
		{"other.example", "lab", ""},
		{"notfreshdry.example", "lab", ""},
		{"freshdry.example", "lab", "another unit"},
		{"blog.freshdry.example", "lab", "another unit"},
		{"x.home.test", "lab", "Garrison's own"},
		{"home.test", "lab", "Garrison's own"},
	} {
		if got := Clash(c.domain, c.unit, "home.test", taken); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s for %s: %q, want %q", c.domain, c.unit, got, c.want)
		}
	}
}

func TestAddressesAtAnOwnDomain(t *testing.T) {
	parse := func(name, entry, public string) *Stack {
		s, err := ParseIn([]byte("source: web\nentrypoint: "+entry+"\nservices:\n  "+entry+": { image: \"x/y:1\", port: 80 }\n  back: { image: \"x/y:1\", port: 80, public: "+public+" }\n  worker: { image: \"x/y:1\" }\nenvironments:\n  main: { private: true }\n  dev: { private: true }\n"), "todo", name)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	web, game := parse("web", "page", "api"), parse("game", "page", "scores")
	unit := &Domains{Domains: []OwnDomain{{Domain: "second.example"}}}
	app := &Domains{Domains: []OwnDomain{{Domain: "first.example", App: "game"}}}
	for _, c := range []struct {
		d            *Domains
		s            *Stack
		env, service string
		want         []string
	}{
		{unit, web, "main", "page", []string{"second.example"}},
		{unit, web, "main", "back", []string{"api.second.example"}},
		{unit, game, "main", "page", []string{"game.second.example"}},
		{unit, web, "main", "worker", nil},
		{unit, web, "dev", "page", nil},
		{app, game, "main", "page", []string{"first.example"}},
		{app, game, "main", "back", []string{"scores.first.example"}},
		{app, web, "main", "page", nil},
		{nil, web, "main", "page", nil},
	} {
		if got := c.d.Hosts(c.s, c.env, c.service); !slices.Equal(got, c.want) {
			t.Errorf("%s %s %s: %v, want %v", c.s.Name, c.env, c.service, got, c.want)
		}
	}
}
