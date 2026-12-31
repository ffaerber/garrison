package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/gitserver/gittest"
)

// changeFiles are the files change n of unit/repo changes, with their
// content at its head ("" for a deleted one).
func changeFiles(t *testing.T, env *gittest.Env, unit, repo string, n int64) map[string]string {
	t.Helper()
	ch := env.Get(unit, repo, n)
	files, err := env.Git.ChangeFiles(context.Background(), unit, repo, n)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = env.Read(unit, repo, f.Path, ch.Head)
	}
	return out
}

func TestProposeModels(t *testing.T) {
	env, g := newGit(t)
	env.Person("root", true)
	env.Person("alice", false)
	env.Repo("garrison", "config", map[string]string{
		"llm/providers.yaml": "# the providers\ndefault: \"local/qwen3.8-27b\"\nproviders:\n  local:\n    url: http://10.0.0.2:11435/v1\n  ollama-cloud:\n    url: https://ollama.com/v1\n",
		"llm/models.yaml": "models:\n  \"local/qwen3.8-27b\": {enabled: true}\n  \"ollama-cloud/glm-5.3\": {enabled: false}\n" +
			"  \"ollama-cloud/kimi-k3\": {enabled: true}\n  \"ollama-cloud/old\": {enabled: false, gone: 2026-10-01}\n",
		"agents/coder/agent.yaml":    "description: Codes\nmodel: \"\"\ntools: [read_file]\n",
		"agents/coder/prompt.md":     "You code.\n",
		"agents/operator/agent.yaml": "description: Operates\nmodel: \"ollama-cloud/kimi-k3\"     # an enabled model\ntools: all\n",
		"agents/operator/prompt.md":  "You operate.\n",
	})
	ctx := context.Background()

	// The default stays; the coder goes on GLM, which is turned on with it;
	// the operator goes back to the default.
	c, err := g.ProposeModels(ctx, "root", "", map[string]string{"coder": "ollama-cloud/glm-5.3", "operator": ""}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ch := env.Get("garrison", "config", int64(c.Number))
	if ch.Author != "root" {
		t.Errorf("change %d by %q", c.Number, ch.Author)
	}
	proposed := changeFiles(t, env, "garrison", "config", int64(c.Number))
	if got := proposed["agents/coder/agent.yaml"]; got != "description: Codes\nmodel: \"ollama-cloud/glm-5.3\"\ntools: [read_file]\n" {
		t.Errorf("coder:\n%s", got)
	}
	if got := proposed["agents/operator/agent.yaml"]; got != "description: Operates\nmodel: \"\"     # an enabled model\ntools: all\n" {
		t.Errorf("operator:\n%s", got)
	}
	if got := proposed["llm/models.yaml"]; !strings.Contains(got, `"ollama-cloud/glm-5.3": {enabled: true}`) || !strings.Contains(got, `"ollama-cloud/old": {enabled: false, gone: 2026-10-01}`) {
		t.Errorf("models:\n%s", got)
	}
	if _, ok := proposed["llm/providers.yaml"]; ok {
		t.Error("the default was not changed, but providers.yaml was")
	}
	if ch.Title != "Models: coder on ollama-cloud/glm-5.3, operator on the default" || !strings.Contains(ch.Body, "**coder** uses ollama-cloud/glm-5.3") {
		t.Errorf("%s\n%s", ch.Title, ch.Body)
	}

	// A new default: providers.yaml, and nothing else when it is on already.
	c, err = g.ProposeModels(ctx, "root", "ollama-cloud/kimi-k3", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	proposed = changeFiles(t, env, "garrison", "config", int64(c.Number))
	if len(proposed) != 1 || !strings.Contains(proposed["llm/providers.yaml"], "default: \"ollama-cloud/kimi-k3\"\nproviders:") ||
		!strings.HasPrefix(proposed["llm/providers.yaml"], "# the providers\n") {
		t.Errorf("default: %v", proposed)
	}

	// A model for pictures, off so far: named, and turned on; the default stays.
	eyes := "ollama-cloud/glm-5.3"
	c, err = g.ProposeModels(ctx, "root", "", nil, &eyes, "")
	if err != nil {
		t.Fatal(err)
	}
	proposed = changeFiles(t, env, "garrison", "config", int64(c.Number))
	if p := proposed["llm/providers.yaml"]; !strings.Contains(p, `sees: "ollama-cloud/glm-5.3"`) || strings.Contains(p, "kimi") ||
		!strings.Contains(proposed["llm/models.yaml"], `"ollama-cloud/glm-5.3": {enabled: true}`) {
		t.Errorf("pictures: %v", proposed)
	}

	// Refused: not a root admin, a model gone or unknown, an agent not
	// there, and nothing to change.
	if _, err := g.ProposeModels(ctx, "alice", "", map[string]string{"coder": "ollama-cloud/glm-5.3"}, nil, ""); !errors.Is(err, ErrForbidden) {
		t.Errorf("alice: %v", err)
	}
	for _, c := range []struct {
		def    string
		choose map[string]string
	}{
		{"ollama-cloud/old", nil},
		{"", map[string]string{"coder": "ollama-cloud/nothing"}},
		{"", map[string]string{"painter": "ollama-cloud/glm-5.3"}},
		{"", map[string]string{"coder": "", "operator": "ollama-cloud/kimi-k3"}},
	} {
		if _, err := g.ProposeModels(ctx, "root", c.def, c.choose, nil, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestSoleRoot(t *testing.T) {
	for _, c := range []struct {
		authors, roots []string
		want           bool
	}{
		{[]string{"admin"}, []string{"admin"}, true},
		{[]string{"admin", "admin"}, []string{"admin"}, true},
		{[]string{"admin", "alice"}, []string{"admin"}, false}, // someone else pushed to it
		{[]string{"alice"}, []string{"admin"}, false},
		{[]string{"admin"}, []string{"admin", "alice"}, false}, // alice can approve
		{nil, []string{"admin"}, false},
	} {
		if _, got := SoleRoot(c.authors, c.roots); got != c.want {
			t.Errorf("%v %v: %v", c.authors, c.roots, got)
		}
	}
}

func TestPeopleLeaveOutThePlatformAccount(t *testing.T) {
	roots := []string{"admin", "felix"}
	got := people(roots, "admin")
	if len(got) != 1 || got[0] != "felix" || len(roots) != 2 {
		t.Errorf("%v (roots %v)", got, roots)
	}
	if _, alone := SoleRoot([]string{"felix"}, got); !alone {
		t.Error("felix, the only person, does not pass his own change")
	}
	if _, alone := SoleRoot([]string{"admin"}, got); alone {
		t.Error("the platform's account passes its own change, an agent's skill")
	}
}
