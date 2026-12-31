package gitops

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeDNS struct {
	names map[string][]string
	down  bool
}

func (f *fakeDNS) LookupHost(_ context.Context, name string) ([]string, error) {
	if f.down {
		return nil, errors.New("no name server answers")
	}
	name = strings.TrimSuffix(name, ".")
	if a, ok := f.names[name]; ok {
		return a, nil
	}
	if _, rest, _ := strings.Cut(name, "."); f.names["*."+rest] != nil {
		return f.names["*."+rest], nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func TestOwnDomains(t *testing.T) {
	dns := &fakeDNS{names: map[string][]string{"home.test": {"203.0.113.7"}}}
	c := &Config{Domain: "home.test", WorkDir: t.TempDir(), DNS: dns}
	write := func(unit, domains string) string {
		dir := filepath.Join(c.WorkDir, unit)
		os.MkdirAll(filepath.Join(dir, "stacks"), 0o755)
		os.WriteFile(filepath.Join(dir, "domains.yaml"), []byte(domains), 0o644)
		os.WriteFile(filepath.Join(dir, "stacks", "game.yaml"), []byte("entrypoint: page\nservices:\n  page: { image: \"x/y:1\", port: 80 }\n  back: { image: \"x/y:1\", port: 80, public: scores }\nenvironments:\n  main: { private: true }\n"), 0o644)
		return dir
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	todo := write("todo", "domains: [{ domain: firstdomain.test, app: game }]\n")
	sync := func(unit, dir string) int {
		t.Helper()
		d, err := c.ownDomains(context.Background(), unit, dir, now)
		if err != nil {
			t.Fatal(err)
		}
		return len(d.Domains)
	}
	state := func(domain, want, detail string) DomainState {
		t.Helper()
		for _, s := range c.domainList() {
			if s.Domain == domain {
				if s.State != want || !strings.Contains(s.Detail, detail) {
					t.Fatalf("%s: %+v, want %s with %q", domain, s, want, detail)
				}
				return s
			}
		}
		t.Fatalf("%s is not listed", domain)
		return DomainState{}
	}
	later := func(d time.Duration) { now = now.Add(d) }

	if sync("todo", todo) != 0 {
		t.Error("in use without a record")
	}
	s := state("firstdomain.test", DomainMissing, "no record for firstdomain.test")
	if len(s.Records) != 2 || s.Records[0] != (Record{"firstdomain.test", "A", "203.0.113.7"}) || s.Records[1] != (Record{"scores.firstdomain.test", "CNAME", "firstdomain.test"}) {
		t.Errorf("records %+v", s.Records)
	}
	dns.names["firstdomain.test"] = []string{"203.0.113.7"}
	if later(time.Minute); sync("todo", todo) != 0 {
		t.Error("looked again after a minute")
	}
	later(lookEvery)
	if sync("todo", todo) != 0 {
		t.Error("in use before its back end has a record")
	}
	state("firstdomain.test", DomainMissing, "scores.firstdomain.test")
	dns.names["scores.firstdomain.test"] = []string{"198.51.100.1"}
	later(lookEvery)
	sync("todo", todo)
	state("firstdomain.test", DomainElsewhere, "198.51.100.1")
	dns.names["scores.firstdomain.test"] = []string{"203.0.113.7"}
	later(lookEvery)
	if sync("todo", todo) != 1 {
		t.Error("not in use though its records are right")
	}
	state("firstdomain.test", DomainRight, "")

	// The next start knows it, and another unit cannot take it.
	c = &Config{Domain: "home.test", WorkDir: c.WorkDir, DNS: dns}
	lab := write("lab", "domains: [{ domain: www.firstdomain.test }, { domain: x.home.test }]\n")
	if sync("lab", lab) != 0 {
		t.Error("lab got todo's domain")
	}
	state("www.firstdomain.test", DomainRefused, "another unit")
	state("x.home.test", DomainRefused, "Garrison's own")

	// Name servers that do not answer change nothing; records that lead
	// away do, after an hour.
	dns.down = true
	if later(2 * time.Hour); sync("todo", todo) != 1 {
		t.Error("lost while no name server answered")
	}
	dns.down = false
	later(lookEvery)
	sync("todo", todo) // right again, now
	delete(dns.names, "firstdomain.test")
	if later(lookEvery); sync("todo", todo) != 1 {
		t.Error("lost at once")
	}
	if later(lostAfter); sync("todo", todo) != 0 {
		t.Error("still in use an hour after its record went")
	}
	// A file that cannot be read keeps what is in use; one that names it no
	// longer frees it.
	dns.names["firstdomain.test"] = []string{"203.0.113.7"}
	later(lookEvery)
	sync("todo", todo)
	write("todo", "domains: [{ domain: nonsense }]\n")
	if d, err := c.ownDomains(context.Background(), "todo", todo, now); err == nil || len(d.Domains) != 1 {
		t.Errorf("an unreadable file: %v, %v", d, err)
	}
	write("todo", "")
	sync("todo", todo)
	write("lab", "domains: [{ domain: firstdomain.test }]\n")
	later(lookEvery)
	if sync("lab", lab) != 0 {
		t.Error("a whole unit's without a record for the names below it")
	}
	state("firstdomain.test", DomainMissing, "*.firstdomain.test")
	dns.names["*.firstdomain.test"] = []string{"203.0.113.7"}
	later(lookEvery)
	if sync("lab", lab) != 1 {
		t.Error("lab's own domain is not in use")
	}
	write("lab", "domains: [{ domain: firstdomain.test, app: nothere }]\n")
	sync("lab", lab)
	state("firstdomain.test", DomainRefused, "no app called nothere")
}
