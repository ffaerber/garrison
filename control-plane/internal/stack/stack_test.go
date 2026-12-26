package stack

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"garrison/templates"
)

func TestParseSpecExample(t *testing.T) {
	data, err := os.ReadFile("testdata/jellyfin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ env, service, want string }{
		{"main", "app", "jellyfin.media"},
		{"main", "admin", "jellyfin-admin.media"},
		{"main", "redis", ""},
		{"dev", "app", "dev-jellyfin.media"},
		{"dev", "admin", "dev-jellyfin-admin.media"},
	} {
		if got := s.ServiceHostname(c.env, c.service); got != c.want {
			t.Errorf("ServiceHostname(%s, %s) = %q, want %q", c.env, c.service, got, c.want)
		}
	}
	if got := s.Services["app"].Volumes["config"].MountPath("config"); got != "/config" {
		t.Errorf("default mount path = %q, want /config", got)
	}
}

const minimal = `
stack: site
unit: homepage
entrypoint: web
services:
  web: { image: nginx:1, port: 80 }
environments:
  main: {}
`

func TestParseDefaultsHostname(t *testing.T) {
	s, err := Parse([]byte(minimal + "  dev: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Environments["main"].Hostname; got != "site.homepage" {
		t.Errorf("main hostname = %q, want site.homepage", got)
	}
	if got := s.Environments["dev"].Hostname; got != "dev-site.homepage" {
		t.Errorf("dev hostname = %q, want dev-site.homepage", got)
	}
	if got := s.Label("dev"); got != "dev-site" {
		t.Errorf("dev label = %q, want dev-site", got)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"a class that is no kind of disk": {
			strings.Replace(minimal, "environments:", "  db:\n    image: d:1\n    volumes:\n      a: { dataset: a, size: 1Gi, class: fast }\nenvironments:", 1),
			"schema",
		},
		"both a pool and a class": {
			strings.Replace(minimal, "environments:", "  db:\n    image: d:1\n    volumes:\n      a: { dataset: a, size: 1Gi, class: hdd, pool: hdd }\nenvironments:", 1),
			"schema",
		},
		"policy block": {
			minimal + "policy: { autonomy: autonomous }\n",
			"policy",
		},
		"unknown entrypoint": {
			strings.Replace(minimal, "entrypoint: web", "entrypoint: api", 1),
			`entrypoint "api" is not a service`,
		},
		"entrypoint without port": {
			strings.Replace(minimal, ", port: 80", "", 1),
			"needs a port",
		},
		"hostname not following the rule": {
			minimal + "  dev: { hostname: site-dev }\n",
			`must have hostname "dev-site.homepage"`,
		},
		"uppercase name": {
			strings.Replace(minimal, "stack: site", "stack: Site", 1),
			"schema",
		},
		"public without port": {
			strings.Replace(minimal, "environments:", "  admin: { image: a:1, public: admin }\nenvironments:", 1),
			"is public and needs a port",
		},
		"a path on the entrypoint": {
			strings.Replace(minimal, ", port: 80", ", port: 80, path: /web", 1),
			"cannot set path",
		},
		"public and path": {
			strings.Replace(minimal, "environments:", "  api: { image: a:1, port: 1, public: api, path: /api }\nenvironments:", 1),
			"routed one way or the other",
		},
		"a path without a port": {
			strings.Replace(minimal, "environments:", "  api: { image: a:1, path: /api }\nenvironments:", 1),
			"needs a port",
		},
		"a path with a trailing slash": {
			strings.Replace(minimal, "environments:", "  api: { image: a:1, port: 1, path: /api/ }\nenvironments:", 1),
			"without a trailing slash",
		},
		"two services on one path": {
			strings.Replace(minimal, "environments:", "  a: { image: a:1, port: 1, path: /api }\n  b: { image: b:1, port: 2, path: /api }\nenvironments:", 1),
			"both use path /api",
		},
		"health without a port": {
			strings.Replace(minimal, "environments:", "  w: { image: a:1, health: /healthz }\nenvironments:", 1),
			"needs a port to ask it on",
		},
		"copies of a service with data": {
			strings.Replace(minimal, "environments:", "  db:\n    image: d:1\n    replicas: 2\n    volumes:\n      a: { dataset: a, size: 1Gi }\nenvironments:", 1),
			"held by one copy at a time",
		},
		"Postgres without its password": {
			strings.Replace(minimal, "environments:", "  db: { image: postgres:19-alpine, env: { DATABASE_PASSWORD_FILE: /run/secrets/db } }\nenvironments:", 1),
			"POSTGRES_PASSWORD_FILE",
		},
		"no replicas": {
			strings.Replace(minimal, "environments:", "  w: { image: a:1, replicas: 0 }\nenvironments:", 1),
			"schema",
		},
		"an empty command": {
			strings.Replace(minimal, "environments:", "  w: { image: a:1, command: [] }\nenvironments:", 1),
			"schema",
		},
		"a job of no service": {
			minimal + "jobs:\n  schema: { service: api, command: [migrate] }\n",
			`job "schema": there is no service "api"`,
		},
		"a job of a service and an image": {
			minimal + "jobs:\n  schema: { service: web, image: a:1, command: [migrate] }\n",
			"schema",
		},
		"a job without a command": {
			minimal + "jobs:\n  schema: { service: web }\n",
			"schema",
		},
		"a job neither before nor after": {
			minimal + "jobs:\n  schema: { service: web, command: [migrate], when: during }\n",
			"schema",
		},
		"a job of seven hours": {
			minimal + "jobs:\n  schema: { service: web, command: [migrate], timeout: 7h }\n",
			"a duration up to 6h",
		},
		"duplicate public name": {
			strings.Replace(minimal, "environments:",
				"  a: { image: a:1, port: 1, public: x }\n  b: { image: b:1, port: 2, public: x }\nenvironments:", 1),
			"both use public name",
		},
		"two volumes at one path": {
			strings.Replace(minimal, "environments:",
				"  db:\n    image: d:1\n    volumes:\n      a: { dataset: a, size: 1Gi, path: /data }\n      b: { dataset: b, size: 1Gi, path: /data }\nenvironments:", 1),
			"at the same path",
		},
		"volume that is both dataset and share": {
			strings.Replace(minimal, "environments:",
				"  db:\n    image: d:1\n    volumes:\n      a: { dataset: a, size: 1Gi, share: lib }\nenvironments:", 1),
			"schema",
		},
		"VM and image both": {
			strings.Replace(minimal, "environments:", "  v:\n    image: a:1\n    vm: { from: \"https://example.org/a.img\", disk: r }\nenvironments:", 1),
			"schema",
		},
		"VM booting from a volume it lacks": {
			strings.Replace(minimal, "environments:", "  v:\n    vm: { from: \"https://example.org/a.img\", disk: root }\nenvironments:", 1),
			`boots from volume "root", which it does not have`,
		},
		"VM with env": {
			strings.Replace(minimal, "environments:", "  vm1:\n    vm: { from: \"https://example.org/a.img\", disk: root }\n    volumes:\n      root: { dataset: root, size: 1Gi }\n    env: { A: b }\nenvironments:", 1),
			"takes no env",
		},
		"VM with a share": {
			strings.Replace(minimal, "environments:", "  vm1:\n    vm: { from: \"https://example.org/a.img\", disk: root }\n    volumes:\n      root: { dataset: root, size: 1Gi }\n      lib: { share: lib }\nenvironments:", 1),
			"is a disk",
		},
		"VM's disk mounted by a container": {
			strings.Replace(minimal, "environments:", "  vm1:\n    vm: { from: \"https://example.org/a.img\", disk: root }\n    volumes:\n      root: { dataset: root, size: 1Gi }\n  c:\n    image: c:1\n    volumes:\n      r: { dataset: root, size: 1Gi }\nenvironments:", 1),
			"is a disk of the VM",
		},
		"hostname too long": {
			strings.Replace(minimal, "stack: site", "stack: "+strings.Repeat("a", 60), 1) + "  staging: {}\n",
			"longer than 63",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.yaml))
			if err == nil {
				t.Fatal("Parse accepted an invalid stack")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

func TestStacksInAConfigRepo(t *testing.T) {
	own := `source: todo
entrypoint: web
services:
  web: { image: "{{registry}}/homepage/todo:{{commit}}", port: 8080 }
environments:
  main: { private: true }
  dev: {}
  preview: {}
`
	s, err := ParseIn([]byte(own), "homepage", "todo")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "todo" || s.Unit != "homepage" || s.Source != "todo" || s.Environments["dev"].Hostname != "dev-todo.homepage" {
		t.Errorf("%+v", s)
	}
	upstream := "entrypoint: web\nservices:\n  web: { image: ghcr.io/immich-app/immich-server:v1.135.3, port: 2283 }\nenvironments:\n  main: { private: true }\n"
	if s, err := ParseIn([]byte(upstream), "photos", "immich"); err != nil || s.Source != "" || s.Environments["main"].Hostname != "immich.photos" {
		t.Errorf("upstream: %+v %v", s, err)
	}
	for name, c := range map[string]struct{ file, data, want string }{
		"other name":        {"todo", "stack: other\n" + own, "leave it out"},
		"other ns":          {"todo", "unit: shop\n" + own, "leave it out"},
		"bad file name":     {"To_do", own, "lowercase"},
		"dev, no source":    {"x", "entrypoint: web\nservices:\n  web: { image: a, port: 80 }\nenvironments:\n  main: {}\n  dev: {}\n", "needs a source repo"},
		"commit, no source": {"x", "entrypoint: web\nservices:\n  web: { image: \"{{registry}}/a/b:{{commit}}\", port: 80 }\nenvironments:\n  main: {}\n", "needs a source repo"},
	} {
		if _, err := ParseIn([]byte(c.data), "homepage", c.file); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// On its own, a stack file names itself.
	if _, err := Parse([]byte(upstream)); err == nil || !strings.Contains(err.Error(), "names its stack and unit") {
		t.Errorf("standalone: %v", err)
	}
}

func TestParseRestore(t *testing.T) {
	r, err := ParseRestore([]byte("stack: todo\nsnapshot: autosnap_2026-11-13_15:00:01_hourly\n"))
	if err != nil || r.Environment != MainEnvironment || r.Stack != "todo" {
		t.Errorf("r = %+v, err = %v", r, err)
	}
	for _, bad := range []string{
		"stack: todo\n",                           // no snapshot
		"stack: ../x\nsnapshot: s\n",              // not a stack name
		"stack: todo\nsnapshot: 'a b'\n",          // not a snapshot name
		"stack: todo\nsnapshot: s\nwhen: never\n", // unknown field
		"stack: todo\nenvironment: Dev\nsnapshot: s\n",
	} {
		if _, err := ParseRestore([]byte(bad)); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestMigrations(t *testing.T) {
	m, err := ParseMigration([]byte("steps:\n  - move: { stack: todo, to: node2 }\n  - apply: { stack: todo }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Applies(); len(got) != 1 || got[0] != "todo/main" {
		t.Errorf("applies %v", got)
	}
	if m.MovedTo(1, "todo", "main") != "node2" || m.MovedTo(0, "todo", "main") != "" || m.MovedTo(1, "todo", "dev") != "" {
		t.Error("MovedTo")
	}
	for _, bad := range []string{"steps: []\n", "steps:\n  - {}\n", "steps:\n  - move: { stack: todo }\n", "steps:\n  - apply: { stack: todo }\n    move: { stack: todo, to: x }\n", "steps:\n  - remove: {}\n"} {
		if _, err := ParseMigration([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	// A run step: a script once, in a service's container.
	m, err = ParseMigration([]byte("steps:\n  - apply: { stack: todo }\n  - run: { stack: todo, service: db, command: [psql, -c, 'UPDATE todos SET done = false'] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if r := m.Steps[1].Run; r == nil || r.Environment != "main" || r.Service != "db" || len(r.Command) != 3 {
		t.Errorf("run step %+v", m.Steps[1].Run)
	}
	for _, bad := range []string{
		"steps:\n  - run: { stack: todo, service: db }\n",                                           // no command
		"steps:\n  - run: { stack: todo, command: [x] }\n",                                          // neither service nor image
		"steps:\n  - run: { stack: todo, service: db, command: [x], when: after }\n",                // it runs as its step
		"steps:\n  - run: { stack: todo, service: db, command: [x] }\n    apply: { stack: todo }\n", // two in one
	} {
		if _, err := ParseMigration([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	s := &Stack{Services: map[string]Service{"db": {Volumes: map[string]Volume{"data": {Dataset: "db"}, "lib": {Share: "media"}}}}}
	alone := WithoutShares(s)
	if _, ok := alone.Services["db"].Volumes["lib"]; ok || len(alone.Services["db"].Volumes) != 1 || len(s.Services["db"].Volumes) != 2 {
		t.Errorf("without shares: %+v, the stack: %+v", alone.Services, s.Services)
	}
}

func TestCopies(t *testing.T) {
	c, err := ParseCopies([]byte("copies:\n  - to: { machine: node2 }\n    every: 1h\n    keep: 24\n  - from: [node2]\n    to: { machine: main, pool: backup }\n    every: 6h\n    keep: 4\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Copies[0].To.Pool != "garrison" || c.Copies[0].Every.Hours() != 1 || c.Copies[1].To.Pool != "backup" {
		t.Errorf("%+v", c.Copies)
	}
	for _, bad := range []string{
		"copies:\n  - to: { machine: node2 }\n    every: 1m\n    keep: 2\n",
		"copies:\n  - to: { machine: node2 }\n    every: 1h\n",
		"copies:\n  - to: {}\n    every: 1h\n    keep: 2\n",
		"copies:\n  - to: { machine: node2 }\n    every: soon\n    keep: 2\n",
		"copies:\n  - to: { machine: node2 }\n    every: 1h\n    keep: 2\n    where: x\n",
	} {
		if _, err := ParseCopies([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMirrors(t *testing.T) {
	m, err := ParseMirrors([]byte("mirrors:\n  - repo: app\n    to: https://github.com/me/todo-app.git\n    token: github-todo\n"))
	if err != nil || m.Mirrors[0].Username != "git" || m.Mirrors[0].Every.Hours() != 8 {
		t.Fatalf("%+v %v", m, err)
	}
	for _, bad := range []string{
		"mirrors:\n  - repo: config\n    to: https://github.com/me/c.git\n    token: t\n",
		"mirrors:\n  - repo: app\n    to: http://github.com/me/a.git\n    token: t\n",
		"mirrors:\n  - repo: app\n    to: https://me:pw@github.com/me/a.git\n    token: t\n",
		"mirrors:\n  - repo: app\n    to: https://github.com/me/a.git\n",
		"mirrors:\n  - repo: app\n    to: https://github.com/me/a.git\n    token: t\n    every: 1m\n",
	} {
		if _, err := ParseMirrors([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOffsite(t *testing.T) {
	o, err := ParseOffsite([]byte("offsite:\n  - to: s3:https://s3.example.com/bucket/garrison\n    password: offsite-password\n    env: offsite-s3\n    every: 24h\n    keep: { daily: 7, monthly: 12 }\n"))
	if err != nil || o.Offsite[0].Every.Hours() != 24 {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range []string{
		"offsite:\n  - to: /mnt/usb\n    password: offsite-p\n    every: 24h\n    keep: { daily: 1 }\n",
		"offsite:\n  - to: s3:x\n    password: db-password\n    every: 24h\n    keep: { daily: 1 }\n",
		"offsite:\n  - to: s3:x\n    password: offsite-p\n    every: 10m\n    keep: { daily: 1 }\n",
		"offsite:\n  - to: s3:x\n    password: offsite-p\n    every: 24h\n",
	} {
		if _, err := ParseOffsite([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A volume names the pool it is made on, or the kind of disk.
func TestVolumePoolOrClass(t *testing.T) {
	s, err := Parse([]byte(strings.Replace(minimal, "environments:", "  db:\n    image: d:1\n    volumes:\n      a: { dataset: a, size: 1Gi, class: hdd }\n      b: { dataset: b, size: 1Gi, pool: nvme-9100pro }\nenvironments:", 1)))
	if err != nil {
		t.Fatal(err)
	}
	v := s.Services["db"].Volumes
	if v["a"].Class != "hdd" || v["b"].Pool != "nvme-9100pro" {
		t.Errorf("%+v", v)
	}
}

// An environment is for Garrison's people or for anyone who signs up, not both.
func TestPrivateOrPublicSignin(t *testing.T) {
	if _, err := Parse([]byte("stack: shop\nunit: u\nentrypoint: web\nservices:\n  web: { image: \"shop:1\", port: 8080 }\nenvironments:\n  main: { signin: public }\n")); err != nil {
		t.Errorf("signin: public refused: %v", err)
	}
	_, err := Parse([]byte("stack: shop\nunit: u\nentrypoint: web\nservices:\n  web: { image: \"shop:1\", port: 8080 }\nenvironments:\n  main: { private: true, signin: public }\n"))
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both taken: %v", err)
	}
	if _, err := Parse([]byte("stack: shop\nunit: u\nentrypoint: web\nservices:\n  web: { image: \"shop:1\", port: 8080 }\nenvironments:\n  main: { signin: everyone }\n")); err == nil {
		t.Error("signin: everyone taken")
	}
}

// Every app template's README shows a stack an agent may propose as it is:
// it parses, and each service with its own code has a health check.
func TestTheTemplatesStacksHaveHealthChecks(t *testing.T) {
	block := regexp.MustCompile("(?s)```yaml\n(source: .*?)```")
	shown := 0
	for _, name := range templates.Apps() {
		m := block.FindStringSubmatch(templates.AppFiles(name, "lab", "example")["README.md"])
		if m == nil {
			continue
		}
		shown++
		s, err := ParseIn([]byte(strings.ReplaceAll(m[1], "<app>", "example")), "lab", "example")
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if w := s.WithoutHealth(); len(w) != 0 {
			t.Errorf("%s: no health for %v", name, w)
		}
	}
	if shown < 5 {
		t.Errorf("only %d templates show a stack", shown)
	}
	s, err := ParseIn([]byte("source: a\nentrypoint: web\nservices:\n  web: { image: \"{{registry}}/lab/a:{{commit}}\", port: 80 }\n  worker: { image: \"{{registry}}/lab/a:{{commit}}\" }\n  other: { image: \"x:1\", port: 81 }\nenvironments:\n  main: {}\n"), "lab", "a")
	if err != nil || strings.Join(s.WithoutHealth(), " ") != "web" {
		t.Errorf("without health: %v, %v", s.WithoutHealth(), err)
	}
}

// The apps the scenarios add are stacks people could write: one the schema
// refuses fails here in a second, not in a VM after an hour.
func TestScenariosStacksParse(t *testing.T) {
	data, err := os.ReadFile("../../../test/e2e/apps/stacks/quotes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseIn(data, "todo", "quotes")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Services["web"].Health; got != "/" {
		t.Errorf("health = %q, want /", got)
	}
}
