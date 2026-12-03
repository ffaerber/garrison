package templates

import (
	"strings"
	"testing"
)

func TestAppFilesTodo(t *testing.T) {
	files := AppFiles("todo", "lab", "example")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "store.go", "main_test.go", "page.html", "Dockerfile", ".gitea/workflows/pipeline.yaml", "README.md"} {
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
}

func TestAppFilesNews(t *testing.T) {
	files := AppFiles("news", "me", "headlines")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "news.go", "main_test.go", "page.html", "news.yaml", "topics.md", "Dockerfile", ".gitea/workflows/pipeline.yaml", "README.md"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, keys(files))
		}
	}
	if !strings.Contains(files["README.md"], "source: headlines") || !strings.Contains(files["README.md"], "main: { private: true }") {
		t.Errorf("README.md: %s", files["README.md"])
	}
	// The pipeline is todo's: one way to build an app.
	if files[".gitea/workflows/pipeline.yaml"] != AppFiles("todo", "me", "headlines")[".gitea/workflows/pipeline.yaml"] {
		t.Error("news's pipeline differs from todo's")
	}
}

func TestAppFilesTopic(t *testing.T) {
	files := AppFiles("topic", "research", "freezedryers")
	for _, p := range []string{"go.mod", "go.sum", "main.go", "news.go", "research.go", "main_test.go", "page.html", "news.yaml", "topics.md", "plan.md", "notes/README.md", "Dockerfile", ".gitea/workflows/pipeline.yaml", "README.md"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, keys(files))
		}
	}
	if !strings.Contains(files["README.md"], "source: freezedryers") || !strings.Contains(files["README.md"], `image: "{{registry}}/research/freezedryers:{{commit}}"`) {
		t.Errorf("README.md: %s", files["README.md"])
	}
	if files[".gitea/workflows/pipeline.yaml"] != AppFiles("todo", "me", "x")[".gitea/workflows/pipeline.yaml"] {
		t.Error("topic's pipeline differs from todo's")
	}
}

func TestAppFilesUnknown(t *testing.T) {
	for _, name := range []string{"", "static-web", "../unit-config", "todo/.."} {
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
