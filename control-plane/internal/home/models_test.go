package home

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/models"
	"garrison/control-plane/internal/secrets"
)

// rootKeys: alice, a root admin, keeps garrison's keys.
type rootKeys struct{ values map[string]string }

func (f *rootKeys) Units(context.Context, string) ([]string, error) { return nil, nil }
func (f *rootKeys) May(_ context.Context, ns, p string) (bool, error) {
	return ns == "garrison" && p == "alice", nil
}
func (f *rootKeys) Names(_ context.Context, ns string) ([]string, error) {
	var out []string
	for k := range f.values {
		if n, ok := strings.CutPrefix(k, ns+"/"); ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}
func (f *rootKeys) Set(ctx context.Context, ns, name, value, p string) error {
	if ok, _ := f.May(ctx, ns, p); !ok {
		return secrets.ErrForbidden
	}
	f.values[ns+"/"+name] = value
	return nil
}
func (f *rootKeys) Delete(ctx context.Context, ns, name, p string) error {
	if ok, _ := f.May(ctx, ns, p); !ok {
		return secrets.ErrForbidden
	}
	if _, ok := f.values[ns+"/"+name]; !ok {
		return fmt.Errorf("%w: no %s", secrets.ErrInvalid, name)
	}
	delete(f.values, ns+"/"+name)
	return nil
}

type fakeProviders struct {
	p        models.Providers
	c        models.Catalog
	agents   []AgentModel
	proposed []string
	chosen   []string
}

func (f *fakeProviders) Agents(context.Context) ([]AgentModel, error) { return f.agents, nil }
func (f *fakeProviders) ProposeModels(_ context.Context, person, def string, choose map[string]string, sees *string) (int, error) {
	if person != "alice" {
		return 0, changes.ErrForbidden
	}
	for _, id := range append([]string{def}, slices.Collect(maps.Values(choose))...) {
		if _, ok := f.c[id]; id != "" && !ok {
			return 0, fmt.Errorf("%w: %s is not offered", models.ErrInvalidProvider, id)
		}
	}
	keys := slices.Sorted(maps.Keys(choose))
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+choose[k])
	}
	f.chosen = append(f.chosen, fmt.Sprintf("%s %s %s", person, def, strings.Join(parts, " ")))
	return 11, nil
}

func (f *fakeProviders) Providers(context.Context) (models.Providers, models.Catalog, bool, error) {
	return f.p, f.c, true, nil
}
func (f *fakeProviders) ProposeProvider(_ context.Context, person, name, apiURL string, include []string) (int, error) {
	if person != "alice" {
		return 0, changes.ErrForbidden
	}
	if err := models.CheckProvider(name, apiURL, include); err != nil {
		return 0, err
	}
	f.proposed = append(f.proposed, fmt.Sprintf("%s %s %s %v", person, name, apiURL, include))
	return 9, nil
}

func TestTheModelsRules(t *testing.T) {
	s, m := server()
	keys := &rootKeys{values: map[string]string{"garrison/llm-ollama-cloud": "sk-ollama"}}
	prov := &fakeProviders{
		p: models.Providers{Default: "ollama-cloud/gpt-oss:120b", Providers: map[string]models.Provider{"ollama-cloud": {URL: "https://ollama.com/v1"}}},
		c: models.Catalog{"ollama-cloud/gpt-oss:120b": {Enabled: true}, "ollama-cloud/qwen": {}},
	}
	s.Secrets, s.Providers = keys, prov
	h := s.APIHandler("https://app.garrison.home.test")
	read := func() modelsJSON {
		var mj modelsJSON
		if err := json.Unmarshal(apiGet(h, "alice", "/v1/models").Body.Bytes(), &mj); err != nil {
			t.Fatal(err)
		}
		return mj
	}

	// Adding a provider stores its key, then proposes it; until its change
	// is merged, it is listed as waiting, never with its key.
	w := apiSend(h, "POST", "alice", "/v1/models/providers", `{"name":"openrouter","url":"https://openrouter.ai/api/v1","key":"sk-or-1","include":["anthropic/*","openai/gpt-6*"]}`)
	if w.Code != 200 || keys.values["garrison/llm-openrouter"] != "sk-or-1" || len(prov.proposed) != 1 || prov.proposed[0] != "alice openrouter https://openrouter.ai/api/v1 [anthropic/* openai/gpt-6*]" {
		t.Fatalf("add: %d %s %v", w.Code, w.Body, prov.proposed)
	}
	if mj := read(); !slices.ContainsFunc(mj.Providers, func(p providerJSON) bool { return p.Name == "openrouter" && p.Pending }) {
		t.Errorf("waiting provider: %+v", mj.Providers)
	}
	if strings.Contains(apiGet(h, "alice", "/v1/models").Body.String(), "sk-or-1") {
		t.Error("the key is answered")
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindSecret}})
	if !slices.ContainsFunc(es, func(e events.Event) bool {
		return strings.Contains(e.Title, "alice set the API key of the LLM provider openrouter") && !strings.Contains(e.Title, "sk-or")
	}) {
		t.Error("the feed has no key set")
	}

	// A provider listed already: only its key is replaced, nothing proposed.
	if w := apiSend(h, "POST", "alice", "/v1/models/providers", `{"name":"ollama-cloud","key":"sk-ollama-2"}`); w.Code != 200 || keys.values["garrison/llm-ollama-cloud"] != "sk-ollama-2" || len(prov.proposed) != 1 {
		t.Errorf("replace: %d %s %v", w.Code, w.Body, prov.proposed)
	}

	// Refused, and no key left behind: a bad name or URL, an empty key, a
	// foreign page, someone who is not a root admin, a key for no provider.
	for _, c := range []struct {
		who, method, path, body string
		code                    int
	}{
		{"alice", "POST", "/v1/models/providers", `{"name":"Groq","url":"https://api.groq.com/openai/v1","key":"k"}`, 400},
		{"alice", "POST", "/v1/models/providers", `{"name":"groq","url":"https://api.groq.com/openai/v1/chat/completions","key":"k"}`, 400},
		{"alice", "POST", "/v1/models/providers", `{"name":"groq","url":"https://api.groq.com/openai/v1","key":""}`, 400},
		{"dave", "POST", "/v1/models/providers", `{"name":"groq","url":"https://api.groq.com/openai/v1","key":"k"}`, 403},
		{"alice", "PUT", "/v1/models/providers/groq/key", `{"key":"k"}`, 400},
		{"dave", "POST", "/v1/models/choice", `{"agents":{"coder":"ollama-cloud/qwen"}}`, 403},
	} {
		if w := apiSend(h, c.method, c.who, c.path, c.body); w.Code != c.code {
			t.Errorf("%s %s %s: %d, want %d: %s", c.who, c.path, c.body, w.Code, c.code, w.Body)
		}
	}
	if w := apiDo(h, "POST", "alice", "/v1/models/providers", "Origin", "https://todo.home.test"); w.Code != 403 {
		t.Errorf("from an app's page: %d", w.Code)
	}
	if _, ok := keys.values["garrison/llm-groq"]; ok {
		t.Error("a refused provider left its key")
	}

	// Every model is offered, those turned on marked; an agent with a model
	// of its own has it.
	prov.agents = []AgentModel{{Name: "coder", Description: "Codes", Model: "ollama-cloud/qwen"}, {Name: "operator", Description: "Operates"}}
	mj := read()
	if len(mj.Offered["ollama-cloud"]) != 2 || len(mj.Enabled) != 1 || len(mj.Agents) != 2 || mj.Agents[0].Model != "ollama-cloud/qwen" || mj.Agents[1].Model != "" {
		t.Errorf("offered %v, on %v, agents %+v", mj.Offered, mj.Enabled, mj.Agents)
	}

	// Deleting a key.
	if w := apiSend(h, "DELETE", "alice", "/v1/models/providers/openrouter/key", ""); w.Code != 200 {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if _, ok := keys.values["garrison/llm-openrouter"]; ok {
		t.Error("not deleted")
	}
}
