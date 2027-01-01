package templates

import (
	"strings"
	"testing"
)

func TestAppFilesWeb(t *testing.T) {
	files := AppFiles("web", "lab", "example")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "db.go", "main_test.go", "page.html", "Dockerfile", ".garrison/build.yaml", "README.md"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, keys(files))
		}
	}
	for p := range files {
		if strings.HasSuffix(p, ".tmpl") {
			t.Errorf("%s keeps its .tmpl", p)
		}
	}
	if !strings.Contains(files["README.md"], "source: example") || !strings.Contains(files["README.md"], `image: "{{registry}}/lab/example:{{commit}}"`) {
		t.Errorf("README.md: %s", files["README.md"])
	}
	if !strings.HasPrefix(files["main.go"], "package main") && !strings.Contains(files["main.go"], "\npackage main") {
		t.Error("main.go is not the app's")
	}
	if !strings.Contains(files["go.mod"], "module example") {
		t.Errorf("go.mod: %s", files["go.mod"])
	}
}

// No example app: what an app does, its unit's agents write (web is
// empty).
func TestNoTodoApp(t *testing.T) {
	if AppFiles("todo", "lab", "example") != nil {
		t.Error("there is a template todo")
	}
}

func TestAppFilesNews(t *testing.T) {
	files := AppFiles("news", "me", "headlines")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "news.go", "main_test.go", "page.html", "news.yaml", "topics.md", "Dockerfile", ".garrison/build.yaml", "README.md"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, keys(files))
		}
	}
	if !strings.Contains(files["README.md"], "source: headlines") || !strings.Contains(files["README.md"], "main: { private: unit }") {
		t.Errorf("README.md: %s", files["README.md"])
	}
	// The pipeline is web's: one way to build an app.
	if files[".garrison/build.yaml"] != AppFiles("web", "me", "headlines")[".garrison/build.yaml"] {
		t.Error("news's pipeline differs from web's")
	}
}

func TestAppFilesTopic(t *testing.T) {
	files := AppFiles("topic", "research", "freezedryers")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "news.go", "research.go", "main_test.go", "page.html", "news.yaml", "topics.md", "plan.md", "notes/README.md", "Dockerfile", ".garrison/build.yaml", "README.md"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, keys(files))
		}
	}
	if !strings.Contains(files["README.md"], "source: freezedryers") || !strings.Contains(files["README.md"], `image: "{{registry}}/research/freezedryers:{{commit}}"`) {
		t.Errorf("README.md: %s", files["README.md"])
	}
	if files[".garrison/build.yaml"] != AppFiles("web", "me", "x")[".garrison/build.yaml"] {
		t.Error("topic's pipeline differs from web's")
	}
}

func TestAppFilesUnknown(t *testing.T) {
	for _, name := range []string{"", "static-web", "../unit-config", "web/.."} {
		if AppFiles(name, "lab", "example") != nil {
			t.Errorf("%q gave files", name)
		}
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestAppFilesWebApp: the pattern web-app's two repos, a Go API with its
// end-to-end tests and a Svelte front end, named after the repo.
func TestAppFilesWebApp(t *testing.T) {
	api := AppFiles("go-api", "bakery", "shop-api")
	for _, f := range []string{"main.go", "events.go", "db.go", "main_test.go", "e2e/e2e_test.go", "migrations/0001_start.sql",
		"openapi.yaml", "compose.yaml", "Dockerfile", "go.mod", "go.sum", ".garrison/build.yaml", "README.md"} {
		if _, ok := api[f]; !ok {
			t.Errorf("go-api has no %s", f)
		}
	}
	if !strings.HasPrefix(api["go.mod"], "module shop-api\n") || !strings.Contains(api["README.md"], "{{registry}}/bakery/shop-api:{{commit}}") {
		t.Errorf("go-api is not named after its repo:\n%s", api["go.mod"])
	}
	web := AppFiles("svelte-web", "bakery", "shop-web")
	for _, f := range []string{"package.json", "package-lock.json", "src/App.svelte", "src/lib/api.js", "src/lib/live.js", "test/api.test.js",
		"nginx.conf.template", "Dockerfile", "compose.yaml", ".garrison/build.yaml", "README.md"} {
		if _, ok := web[f]; !ok {
			t.Errorf("svelte-web has no %s", f)
		}
	}
	if !strings.Contains(web["package.json"], `"name": "shop-web"`) || !strings.Contains(web["README.md"], "{{commit:shop-web}}") {
		t.Errorf("svelte-web is not named after its repo:\n%s", web["package.json"])
	}
}
