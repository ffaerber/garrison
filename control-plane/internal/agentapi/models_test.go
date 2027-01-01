package agentapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/models"
)

type recorded struct {
	mu sync.Mutex
	es []events.Event
}

func (r *recorded) Record(_ context.Context, e events.Event) {
	r.mu.Lock()
	r.es = append(r.es, e)
	r.mu.Unlock()
}

func TestModelsRouteAndSeed(t *testing.T) {
	// A provider: lists its models, and says which key it got.
	var listed atomic.Value
	listed.Store(`{"data":[{"id":"small"},{"id":"large"}]}`)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, listed.Load().(string))
			return
		}
		http.NotFound(w, r)
	}))
	defer provider.Close()

	env, g := newGit(t)
	env.Repo("garrison", "config", map[string]string{"README.md": "config\n"})
	file := func(path string) string { return env.Read("garrison", "config", path, "main") }
	// commits are the messages of main's commits since it was made, oldest first.
	commits := func() []string {
		cs, _ := env.Git.Commits(context.Background(), "garrison", "config", "main", "", 50)
		var out []string
		for i := len(cs) - 2; i >= 0; i-- {
			out = append(out, strings.SplitN(cs[i].Message, "\n", 2)[0])
		}
		return out
	}
	pulls := func() []gitserver.ChangeOut { return env.Changes("garrison", "config", "all") }

	dir := t.TempDir()
	installKey := filepath.Join(dir, "llm-api-key")
	os.WriteFile(installKey, []byte("install-key"), 0o600)
	keys := filepath.Join(dir, "llm-keys")
	os.Mkdir(keys, 0o700)
	rec := &recorded{}
	m := &Models{
		Git: g, KeyDir: keys,
		InstallURL: provider.URL + "/v1", InstallModel: "small", InstallKey: installKey,
		Events: rec, Domain: "home.test",
	}
	ctx := context.Background()

	// Before any files: the install's LLM.
	if llm, model, _ := m.Route(ctx, "todo/dev", ""); llm.URL != provider.URL+"/v1" || model != "small" || llm.key() != "install-key" {
		t.Fatalf("before the files: %s %s", llm.URL, model)
	}

	// The first sync writes the install's LLM and its models to main.
	if _, err := m.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if len(commits()) != 1 ||
		!strings.Contains(file("llm/providers.yaml"), `default: "local/small"`) ||
		!strings.Contains(file("llm/models.yaml"), `"local/small": {enabled: true`) ||
		!strings.Contains(file("llm/models.yaml"), `"local/large": {enabled: false`) {
		t.Fatalf("seed: %v\n%s\n%s", commits(), file("llm/providers.yaml"), file("llm/models.yaml"))
	}

	// Routed by the files now; the install's key serves its provider until
	// llm-keys has one.
	llm, model, full := m.Route(ctx, "todo/dev", "local/small")
	if llm.URL != provider.URL+"/v1" || model != "small" || full != "local/small" || llm.key() != "install-key" {
		t.Errorf("routed: %s %s %s", llm.URL, model, full)
	}
	os.WriteFile(filepath.Join(keys, "local"), []byte("own-key"), 0o600)
	if llm, _, _ := m.Route(ctx, "todo/dev", ""); llm.key() != "own-key" {
		t.Errorf("key: %q", llm.key())
	}

	// A model that is off: the default, and the feed is told once.
	for range 2 {
		if _, model, full := m.Route(ctx, "todo/dev", "large"); model != "small" || full != "local/small" {
			t.Errorf("fallback: %s %s", model, full)
		}
	}
	if len(rec.es) != 1 || rec.es[0].Kind != events.KindModel || rec.es[0].Unit != "todo" ||
		!strings.Contains(rec.es[0].Detail, "local/large is not enabled") || !strings.Contains(rec.es[0].Link, "garrison/config/src/branch/main/agents/dev/agent.yaml") {
		t.Errorf("feed: %+v", rec.es)
	}

	// Nothing changed at the provider: nothing to commit.
	if _, err := m.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if len(commits()) != 1 {
		t.Errorf("committed again: %v", commits())
	}

	// Only new models: on main at once, turned off, without a pull request.
	listed.Store(`{"data":[{"id":"small"},{"id":"large"},{"id":"glm-5.3"}]}`)
	if link, err := m.Sync(ctx); err != nil || link != "" {
		t.Fatal(link, err)
	}
	if cs := commits(); len(cs) != 2 || !strings.HasPrefix(cs[1], "Models, turned off: local: 1 new") || len(pulls()) != 0 ||
		!strings.Contains(file("llm/models.yaml"), `"local/glm-5.3": {enabled: false`) {
		t.Fatalf("added: %v %d\n%s", cs, len(pulls()), file("llm/models.yaml"))
	}

	// One gone: proposed, for a person to see which agents it touches.
	listed.Store(`{"data":[{"id":"small"},{"id":"glm-5.3"}]}`)
	link, err := m.Sync(ctx)
	if err != nil || len(pulls()) != 1 || link != pulls()[0].URL {
		t.Fatal(link, err)
	}
	if ch := pulls()[0]; len(commits()) != 2 || ch.Title != "Models: local: 1 retired" {
		t.Errorf("gone: %v %q", commits(), ch.Title)
	}

	// Chosen to look at pictures a moment ago: a picture sent now finds it,
	// though the files read before are kept for a minute.
	if _, _, ok := m.Sees(ctx); ok {
		t.Error("a model looks at pictures, and none was chosen")
	}
	env.Write("garrison", "config", "main", "Pictures", map[string]string{"llm/providers.yaml": file("llm/providers.yaml") + "\nsees: \"local/small\"\n"})
	m.read = m.read.Add(-2 * noneFor)
	if llm, name, ok := m.Sees(ctx); !ok || name != "small" || llm.URL != provider.URL+"/v1" {
		t.Errorf("just chosen: %v %s", ok, name)
	}
}

func TestOnlyAdded(t *testing.T) {
	for _, c := range []struct {
		changes []models.Change
		want    bool
	}{
		{nil, false},
		{[]models.Change{{Provider: "a", Added: []string{"a/x"}}, {Provider: "b", Unreachable: "401"}}, true},
		{[]models.Change{{Provider: "a", Added: []string{"a/x"}}, {Provider: "b", Gone: []string{"b/y"}}}, false},
		{[]models.Change{{Provider: "a", Dropped: []string{"a/z"}}}, false},
	} {
		if got := onlyAdded(c.changes); got != c.want {
			t.Errorf("%+v: %v", c.changes, got)
		}
	}
}
