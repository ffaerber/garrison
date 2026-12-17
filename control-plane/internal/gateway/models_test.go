package gateway

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
)

const testProviders = `default: ollama-cloud/gpt-oss:120b
providers:
  ollama-cloud:
    url: https://ollama.com/v1
  openrouter:
    url: https://openrouter.ai/api/v1
`

const testModels = `models:
  "ollama-cloud/gpt-oss:120b": {enabled: true}
  "ollama-cloud/qwen3-coder": {enabled: false}
  "openrouter/anthropic/claude-sonnet-5.5": {enabled: true}
  "openrouter/openai/gpt-5-mini": {enabled: true, gone: 2026-11-10}
`

func TestModelChecks(t *testing.T) {
	env, g := newGit(t)
	// set writes files to main and to abc, the change's head.
	set := func(files map[string]string) {
		env.Write("garrison", "config", "main", "Models", files)
		env.Git.DeleteBranch(context.Background(), "garrison", "config", "abc")
		if _, err := env.Git.MakeBranch(context.Background(), "garrison", "config", "abc", "main"); err != nil {
			t.Fatal(err)
		}
	}
	env.Repo("garrison", "config", map[string]string{"README.md": "config\n"})
	set(map[string]string{"llm/providers.yaml": testProviders, "llm/models.yaml": testModels})
	ctx := context.Background()

	list := []agents.Agent{
		{Name: "default"},
		{Name: "bare", Model: "gpt-oss:120b"},
		{Name: "routed", Model: "openrouter/anthropic/claude-sonnet-5.5"},
		{Name: "off", Model: "qwen3-coder"},
		{Name: "retired", Model: "openrouter/openai/gpt-5-mini"},
		{Name: "typo", Model: "openrouter/anthropic/claude-sonet"},
	}
	got, err := g.modelProblems(ctx, "garrison", "abc", list)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !strings.HasPrefix(got[0], "agents/off: model ollama-cloud/qwen3-coder is not enabled") ||
		!strings.Contains(got[1], "retired") || !strings.Contains(got[2], "not a model") ||
		!strings.Contains(got[0], "the enabled ones: ollama-cloud/gpt-oss:120b, openrouter/anthropic/claude-sonnet-5.5") {
		t.Errorf("problems:\n%s", strings.Join(got, "\n"))
	}

	// The tool lists them for agents, and for the people asking them.
	out, err := (&Tools{Gitea: g}).listModels(ctx)
	if err != nil || !strings.Contains(out, "The default, for agents whose agent.yaml has model empty: ollama-cloud/gpt-oss:120b") ||
		!strings.Contains(out, "- openrouter/anthropic/claude-sonnet-5.5\n") || !strings.Contains(out, "not enabled (a root admin may enable one in llm/models.yaml): ollama-cloud/qwen3-coder") ||
		!strings.Contains(out, "Retired; agents naming one use the default: openrouter/openai/gpt-5-mini (since 2026-11-10)") {
		t.Errorf("list_models: %v\n%s", err, out)
	}

	// The agents are garrison's: a unit's change is not refused for them.
	if got, _ := g.modelProblems(ctx, "todo", "abc", list); len(got) != 0 {
		t.Errorf("todo: %v", got)
	}

	// A broken model list refuses garrison's own change, not the units'.
	set(map[string]string{"llm/models.yaml": "models:\n  \"ollama-cloud/gpt-oss:120b\": {enabled: false}\n"})
	if got, _ := g.modelProblems(ctx, "garrison", "abc", nil); len(got) != 1 || !strings.Contains(got[0], "must be enabled") {
		t.Errorf("garrison: %v", got)
	}
	if got, _ := g.modelProblems(ctx, "todo", "abc", list); len(got) != 0 {
		t.Errorf("todo, with garrison's list broken: %v", got)
	}

	// An installation without the files: no checks.
	set(map[string]string{"llm/models.yaml": "", "llm/providers.yaml": ""})
	if got, err := g.modelProblems(ctx, "todo", "abc", list); err != nil || len(got) != 0 {
		t.Errorf("without files: %v %v", got, err)
	}
	if out, _ := (&Tools{Gitea: g}).listModels(ctx); !strings.Contains(out, "no model list yet") {
		t.Errorf("list_models without files: %s", out)
	}
}

func TestProposeFiles(t *testing.T) {
	env, g := newGit(t)
	env.Repo("garrison", "config", map[string]string{"llm/models.yaml": "old"})
	ctx := context.Background()
	// open is the one open change: its branch is garrison/models-<time>.
	open := func() gitserver.ChangeOut {
		t.Helper()
		chs := env.Changes("garrison", "config", "open")
		if len(chs) > 1 {
			t.Fatalf("%d open", len(chs))
		}
		if len(chs) == 0 {
			return gitserver.ChangeOut{}
		}
		return chs[0]
	}
	gone := func(branch string) bool {
		bs, _ := env.Git.Branches(ctx, "garrison", "config")
		return !slices.ContainsFunc(bs, func(b gitserver.BranchOut) bool { return b.Name == branch })
	}
	propose := func(content string) string {
		t.Helper()
		var files map[string][]byte
		if content != "" {
			files = map[string][]byte{"llm/models.yaml": []byte(content)}
		}
		link, err := g.ProposeFiles(ctx, "garrison", "config", "garrison/models", "Models", "body", files)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	link := propose("new")
	first := open()
	if !strings.HasPrefix(first.Head, "garrison/models-") || link != first.URL || env.Read("garrison", "config", "llm/models.yaml", first.Head) != "new" {
		t.Fatalf("first: %s %+v", link, first)
	}
	// The same again: left as it is.
	propose("new")
	if n := len(changesOf(env, "garrison", "config")); n != 1 {
		t.Errorf("proposed again: %d changes", n)
	}
	// Other files: the old one closed and its branch gone, a new one, on a
	// branch of a new name, from main.
	time.Sleep(2 * time.Millisecond)
	propose("newer")
	second := open()
	if second.Head == first.Head || !gone(first.Head) || env.Get("garrison", "config", first.Number).State != gitserver.Closed ||
		env.Read("garrison", "config", "llm/models.yaml", second.Head) != "newer" {
		t.Errorf("replaced: %+v", second)
	}
	// Nothing to propose: closed, branch gone.
	if link := propose(""); link != "" || open().Number != 0 || !gone(second.Head) {
		t.Errorf("closed: %s", link)
	}
}

// The agents a new installation starts with use only tools the gateway has.
func TestTheShippedAgentsUseRealTools(t *testing.T) {
	files := shippedFiles(agents.PlatformFiles())
	got, problems, err := agents.Load(context.Background(), files, files, agents.PlatformUnit, ToolNames())
	if err != nil || len(problems) > 0 || len(got) < 3 {
		t.Fatalf("%d agents, %v %v", len(got), problems, err)
	}
}

// shippedFiles serves a template's files as a config repo.
type shippedFiles map[string]string

func (f shippedFiles) Read(_ context.Context, path string) (string, error) {
	c, ok := f[path]
	if !ok {
		return "", agents.ErrNotExist
	}
	return c, nil
}

func (f shippedFiles) List(_ context.Context, dir string) ([]agents.Entry, error) {
	seen := map[string]string{}
	for p := range f {
		rest, ok := strings.CutPrefix(p, dir+"/")
		if !ok {
			continue
		}
		name, _, sub := strings.Cut(rest, "/")
		seen[name] = map[bool]string{true: "dir", false: "file"}[sub]
	}
	if len(seen) == 0 {
		return nil, agents.ErrNotExist
	}
	var out []agents.Entry
	for name, typ := range seen {
		out = append(out, agents.Entry{Name: name, Type: typ})
	}
	return out, nil
}
