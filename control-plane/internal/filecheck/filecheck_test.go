package filecheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"garrison/templates"
)

func TestKindOf(t *testing.T) {
	for _, c := range []struct {
		unit, repo string
		want       Kind
	}{
		{"garrison", "config", PlatformConfig}, {"bakery", "config", Config}, {"garrison", "traefik", System}, {"bakery", "shop-api", App},
	} {
		if got := KindOf(c.unit, c.repo); got != c.want {
			t.Errorf("%s/%s: %v, want %v", c.unit, c.repo, got, c.want)
		}
	}
}

// TestBrokenFilesAreNamed: each kind of mistake, with the file and why.
func TestBrokenFilesAreNamed(t *testing.T) {
	stackOK := "entrypoint: web\nservices:\n  web: { image: nginx:1, port: 8080 }\nenvironments:\n  main: {}\n"
	for _, c := range []struct {
		name string
		kind Kind
		path string
		data string
		want string // "" for fine
	}{
		{"any YAML", App, "compose.yaml", "a: 1\nb: [\n", "not valid YAML: line"},
		{"two documents", System, "kubernetes.yaml", "kind: A\n---\nkind: B\n", ""},
		{"a broken second document", System, "kubernetes.yaml", "kind: A\n---\nkind: [\n", "not valid YAML"},
		{"glued lines", Config, "stacks/todo.yaml", stackOK + "  dev: { private: true }jobs:\n", "not valid YAML"},
		{"any JSON", App, "package.json", "{\"name\": \"x\",\n}", "not valid JSON: line 2"},
		{"other files", App, "main.go", "package main {", ""},
		{"templates", App, "chart/templates/deploy.yaml", "kind: {{ .Values.kind }\n", ""},
		{"a template's lines", System, "dynamic.yaml", "http:\n{{- if .X }}\n  a: 1\n{{- end }}\n", ""},
		{"a stack", Config, "stacks/todo.yaml", stackOK, ""},
		{"a stack's mistake", Config, "stacks/todo.yaml", "entrypoint: web\nservices:\n  web: { image: nginx:1, port: 8080, colour: red }\nenvironments:\n  main: {}\n", "colour"},
		{"a stack as .yml", Config, "stacks/todo.yml", stackOK, "name it todo.yaml"},
		{"own domains", Config, "domains.yaml", "domains: [{ domain: 'https://a.example' }]\n", "not a domain"},
		{"the switch", Config, "autonomy.yaml", "decide: maybe\n", "decide"},
		{"a migration", Config, "migrations/once.yaml", "steps: []\n", "step"},
		{"a build", App, ".garrison/build.yaml", "on:\n  push:\n    branches: [\"**\"]\nsteps: []\n", "no steps"},
		{"an upkeep", App, ".garrison/upkeep.yaml", "fresh:\n  - file: news.yaml\n    within: soon\n", "within"},
		{"a dashboard", App, "dashboards/shop.json", `{"title": "Shop"}`, "panels"},
		{"a dashboard that is one", App, "dashboards/shop.json", `{"title": "Shop", "panels": []}`, ""},
		{"an API", App, "openapi.yaml", "openapi: 3.1.0\ninfo: { title: x, version: \"1\" }\npaths: {}\n", "no paths"},
		{"an API's path", App, "openapi.yaml", "openapi: 3.1.0\npaths:\n  items: {}\n", "does not start with /"},
		{"stacks are config's only", App, "stacks/todo.yaml", "anything: 1\n", ""},
		{"pools", PlatformConfig, "storage/pools.yaml", "pools: 3\n", "pools"},
		{"a blueprint of someone else's", App, "blueprint/blueprint.yaml", "anything: 1\n", ""},
	} {
		got := File(c.kind, "bakery", c.path, []byte(c.data))
		switch {
		case c.want == "" && got != "":
			t.Errorf("%s: %s refused: %s", c.name, c.path, got)
		case c.want != "" && !strings.Contains(got, c.want):
			t.Errorf("%s: %s: got %q, want it to say %q", c.name, c.path, got, c.want)
		}
	}
}

// TestADraftOfABlueprintIsChecked: in a topic of the unit research, as it
// would be in garrison/config.
func TestADraftOfABlueprintIsChecked(t *testing.T) {
	for _, c := range []struct{ path, data, want string }{
		{"blueprint/blueprint.yaml", "areas: [media]\nask:\n  - { question: Which one, else: a folder, files added with the file browser }\n", "a text with a comma stands in quotes"},
		{"blueprint/blueprint.yaml", "areas: [media]\n", "is needed"},
		{"blueprint/stacks/player.yaml", "services: {}\n", "service"},
		{"blueprint/stacks/player.yaml", "entrypoint: web\nservices:\n  web: { image: nginx:1, port: 8080 }\nenvironments:\n  main: {}\n", ""},
		{"blueprint/README.md", "# A draft\n", ""},
		{"other/blueprint.yaml", "anything: 1\n", ""},
	} {
		got := File(App, "research", c.path, []byte(c.data))
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want it to say %q", c.path, got, c.want)
		}
	}
}

// TestRepoListsEveryProblem, by path.
func TestRepoListsEveryProblem(t *testing.T) {
	got := Repo(App, "bakery", map[string][]byte{"b.yaml": []byte("x: ["), "a.json": []byte("{"), "ok.yaml": []byte("x: 1")})
	if len(got) != 2 || !strings.HasPrefix(got[0], "a.json: ") || !strings.HasPrefix(got[1], "b.yaml: ") {
		t.Fatalf("%q", got)
	}
}

// TestGarrisonsOwnTemplatesPass: what new repos start with passes the
// check it will meet on its first push.
func TestGarrisonsOwnTemplatesPass(t *testing.T) {
	for _, app := range templates.Apps() {
		files := map[string][]byte{}
		for p, c := range templates.AppFiles(app, "bakery", "shop") {
			files[p] = []byte(c)
		}
		if got := Repo(App, "bakery", files); len(got) > 0 {
			t.Errorf("template %s: %q", app, got)
		}
	}
	for dir, kind := range map[string]Kind{templates.Unit: Config, templates.Platform: PlatformConfig} {
		files := map[string][]byte{}
		for p, c := range templates.Files(dir) {
			files[strings.TrimPrefix(p, dir+"/")] = []byte(c)
		}
		if got := Repo(kind, "bakery", files); len(got) > 0 {
			t.Errorf("%s: %q", dir, got)
		}
	}
}

// TestTheSystemStacksPass: garrison/<stack>, as the installer pushes them.
func TestTheSystemStacksPass(t *testing.T) {
	root := "../../../garrison"
	stacks, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range stacks {
		if !st.IsDir() {
			continue
		}
		files := map[string][]byte{}
		dir := filepath.Join(root, st.Name())
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(dir, p)
				files[filepath.ToSlash(rel)] = data
			}
			return nil
		})
		if got := Repo(System, "garrison", files); len(got) > 0 {
			t.Errorf("garrison/%s: %q", st.Name(), got)
		}
	}
}
