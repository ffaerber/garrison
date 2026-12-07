package home

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/models"
	"garrison/control-plane/internal/secrets"
)

// Providers is what the Models page needs of garrison's config.
type Providers interface {
	// Providers are llm/providers.yaml and llm/models.yaml on main; ok is
	// false while there are none.
	Providers(ctx context.Context) (models.Providers, models.Catalog, bool, error)
	// ProposeProvider proposes providers.yaml with the provider added, as
	// person, and returns the pull request's number. A name, URL or pattern
	// that cannot be one is models.ErrInvalidProvider; someone who may not,
	// changes.ErrForbidden.
	ProposeProvider(ctx context.Context, person, name, apiURL string, include []string) (int, error)
	// Agents are garrison's agents, each with the model its agent.yaml
	// names, as <provider>/<model>, or "" for the default.
	Agents(ctx context.Context) ([]AgentModel, error)
	// ProposeModels proposes def as the default model and the agents of
	// choose on theirs ("" for the default), as person, in one change, and
	// returns its number. A model not offered, or nothing to change, is
	// models.ErrInvalidProvider.
	ProposeModels(ctx context.Context, person, def string, choose map[string]string) (int, error)
}

// AgentModel is an agent and the model it uses.
type AgentModel struct {
	Name, Description string
	Model             string // <provider>/<model>; "" for the default
}

// modelGroup is one provider's models, for the page's choices.
type modelGroup struct {
	Provider string
	Models   []modelChoice
}

type modelChoice struct {
	ID, Name string // <provider>/<model>, and <model>
	Enabled  bool
}

// providerRow is one provider on the Models page.
type providerRow struct {
	Name, URL      string
	Include        []string
	Key            bool // a key is stored here (else it may be on the machine)
	Enabled, Total int  // of its models in models.yaml
	Default        bool // the default model is one of its
	Pending        bool // its key is saved, but providers.yaml does not list it yet
}

// modelsView is the Models page.
type modelsView struct {
	Providers []providerRow
	Default   string
	None      bool   // garrison's config has no providers.yaml yet
	Provider  string // the provider whose key the form is for, from ?provider=
	Name, URL string // the form's, after an error
	Include   string
	Notice    string
	Error     string
	ModelsURL string // models.yaml in Gitea, where models are turned on
	// Choosing the models: every model offered, by provider, and the agents.
	Groups []modelGroup
	Agents []AgentModel
}

func (s *Server) modelsView(ctx context.Context) (*modelsView, error) {
	v := &modelsView{ModelsURL: fmt.Sprintf("https://git.%s/%s/%s/src/branch/main/%s", s.Domain, models.Unit, models.Repo, models.ModelsFile)}
	p, catalog, ok, err := s.Providers.Providers(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		v.None = true
		return v, nil
	}
	stored, err := s.Secrets.Names(ctx, secrets.PlatformUnit)
	if err != nil {
		return nil, err
	}
	v.Default = p.Default
	def, _, _ := p.Resolve("")
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range p.Providers {
			if !yield(k) {
				return
			}
		}
	}) {
		row := providerRow{Name: name, URL: p.Providers[name].URL, Include: p.Providers[name].Include,
			Key: slices.Contains(stored, models.KeySecret(name)), Default: name == def}
		for id, m := range catalog {
			if strings.HasPrefix(id, name+"/") && m.Gone == "" {
				row.Total++
				if m.Enabled {
					row.Enabled++
				}
			}
		}
		v.Providers = append(v.Providers, row)
		g := modelGroup{Provider: name}
		for _, id := range catalog.Offered() {
			if m, ok := strings.CutPrefix(id, name+"/"); ok {
				g.Models = append(g.Models, modelChoice{ID: id, Name: m, Enabled: catalog[id].Enabled})
			}
		}
		if len(g.Models) > 0 {
			v.Groups = append(v.Groups, g)
		}
	}
	if v.Agents, err = s.Providers.Agents(ctx); err != nil {
		return nil, err
	}
	// Keys saved for providers still waiting for their change to be merged.
	for _, secret := range stored {
		if name, ok := models.ProviderOf(secret); ok {
			if _, listed := p.Providers[name]; !listed {
				v.Providers = append(v.Providers, providerRow{Name: name, Key: true, Pending: true})
			}
		}
	}
	return v, nil
}

// modelsPage lists the LLM providers, for root admins.
func (s *Server) modelsPage(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if s.Providers == nil || s.Secrets == nil {
		http.NotFound(w, r)
		return
	}
	if !v.All {
		http.Error(w, "only root admins manage the LLM providers", http.StatusForbidden)
		return
	}
	view, err := s.modelsView(r.Context())
	if err != nil {
		log.Printf("home: models: %v", err)
		http.Error(w, "the providers cannot be listed right now; try again", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	if name := q.Get("provider"); models.ValidNewProvider(name) {
		view.Provider = name
		switch q.Get("done") {
		case "key":
			view.Notice = fmt.Sprintf("Saved the key of %s. The agents use it within a minute.", name)
		case "deleted":
			view.Notice = fmt.Sprintf("Deleted the key of %s. The agents stop using it within a minute.", name)
		}
	}
	s.render(w, "page", feedPage{Who: v.Person, Domain: s.Domain, All: v.All, Now: s.now(), Models: view})
}

// modelsPost adds a provider (action=add: name, url, key, include), sets
// the key of one (action=key: name, key), deletes it (action=delete: name),
// or proposes the models agents use (action=choose: default, and
// agent-<name> for each agent, empty for the default).
func (s *Server) modelsPost(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if s.Providers == nil || s.Secrets == nil {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Origin") != "https://"+s.Domain {
		http.Error(w, "this form is only taken from the dashboard's own page", http.StatusForbidden)
		return
	}
	if !v.All {
		http.Error(w, "only root admins manage the LLM providers", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, secrets.MaxValue+16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the key is too long", http.StatusRequestEntityTooLarge)
		return
	}
	f := r.PostForm
	in := modelsInput{Action: f.Get("action"), Name: strings.TrimSpace(f.Get("name")), URL: strings.TrimSpace(f.Get("url")),
		Key: strings.TrimSpace(f.Get("key")), Default: strings.TrimSpace(f.Get("default")), Choose: map[string]string{}}
	for _, p := range strings.FieldsFunc(f.Get("include"), func(c rune) bool { return c == ',' || c == ' ' || c == '\n' }) {
		in.Include = append(in.Include, p)
	}
	for k, vals := range f {
		if a, ok := strings.CutPrefix(k, "agent-"); ok && len(vals) > 0 {
			in.Choose[a] = strings.TrimSpace(vals[0])
		}
	}
	res, err := s.changeModels(r.Context(), v, in, "")
	if err != nil {
		status := statusOf(err)
		view, verr := s.modelsView(r.Context())
		if verr != nil {
			http.Error(w, err.Error(), status)
			return
		}
		view.Error, view.Name, view.URL, view.Include, view.Provider = err.Error(), in.Name, in.URL, f.Get("include"), in.Name
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		s.render(w, "page", feedPage{Who: v.Person, Domain: s.Domain, All: v.All, Now: s.now(), Models: view})
		return
	}
	if res.Change > 0 {
		http.Redirect(w, r, changes.Path(models.Unit, models.Repo, res.Change), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/models?"+url.Values{"provider": {in.Name}, "done": {res.Done}}.Encode(), http.StatusSeeOther)
}

// modelsInput is what a root admin does on the Models page: action add (a
// provider: Name, URL, Key, Include), key (a provider's new key: Name,
// Key), delete (its key: Name) or choose (the Default model, and the model
// of each agent in Choose, "" for the default).
type modelsInput struct {
	Action, Name, URL, Key string
	Include                []string
	Default                string
	Choose                 map[string]string
}

// modelsDone is what changeModels did: a change it opened (Change), or
// what it did at once (Done: key or deleted).
type modelsDone struct {
	Change int    `json:"change,omitempty"`
	Done   string `json:"done,omitempty"`
}

// changeModels does in, as v, a root admin. where says where it was done,
// e.g. " in the app".
func (s *Server) changeModels(ctx context.Context, v events.Visibility, in modelsInput, where string) (modelsDone, error) {
	if s.Providers == nil || s.Secrets == nil {
		return modelsDone{}, refusal{http.StatusNotFound, "there are no models here"}
	}
	if !v.All {
		return modelsDone{}, refusal{http.StatusForbidden, "only root admins manage the LLM providers"}
	}
	name := in.Name
	failed := func(err error) (modelsDone, error) {
		if statusOf(err) == http.StatusServiceUnavailable {
			log.Printf("home: %s: models %s %s: %v", v.Person, in.Action, name, err)
		}
		return modelsDone{}, err
	}
	if in.Action == "choose" {
		n, err := s.Providers.ProposeModels(ctx, v.Person, in.Default, in.Choose)
		if err != nil {
			return failed(err)
		}
		return modelsDone{Change: n}, nil
	}
	if !models.ValidNewProvider(name) {
		return failed(fmt.Errorf("%w: a provider's name is lowercase letters, digits and dashes, at most %d, e.g. openrouter", models.ErrInvalidProvider, models.MaxNewProvider))
	}
	p, _, _, err := s.Providers.Providers(ctx)
	if err != nil {
		return failed(err)
	}
	_, exists := p.Providers[name]
	record := func(title string) {
		s.Events.Record(ctx, events.Event{Source: events.SourceHome, Kind: events.KindSecret, Status: events.StatusOK,
			Unit: models.Unit, Repo: models.Repo, Audience: events.AudienceMembers, Actor: v.Person, StartedBy: v.Person,
			Title: title + where, Link: "https://" + s.Domain + "/models?provider=" + url.QueryEscape(name)})
	}
	switch in.Action {
	case "add":
		if !exists {
			// Checked before the key is stored, so a refused provider
			// leaves no key behind.
			if err := models.CheckProvider(name, in.URL, in.Include); err != nil {
				return failed(err)
			}
		}
		fallthrough
	case "key":
		if in.Action == "key" && !exists {
			return failed(fmt.Errorf("%w: %s has no provider %s; add it first", models.ErrInvalidProvider, models.ProvidersFile, name))
		}
		if err := secrets.CheckValue(in.Key); err != nil {
			return failed(fmt.Errorf("%w: the API key is empty or not text", secrets.ErrInvalid))
		}
		if err := s.Secrets.Set(ctx, secrets.PlatformUnit, models.KeySecret(name), in.Key, v.Person); err != nil {
			return failed(err)
		}
		record(fmt.Sprintf("%s set the API key of the LLM provider %s", v.Person, name))
		if !exists {
			n, err := s.Providers.ProposeProvider(ctx, v.Person, name, in.URL, in.Include)
			if err != nil {
				return failed(fmt.Errorf("the key of %s is saved, but %s could not be proposed: %w", name, models.ProvidersFile, err))
			}
			return modelsDone{Change: n}, nil
		}
		return modelsDone{Done: "key"}, nil
	case "delete":
		if err := s.Secrets.Delete(ctx, secrets.PlatformUnit, models.KeySecret(name), v.Person); err != nil {
			return failed(err)
		}
		record(fmt.Sprintf("%s deleted the API key of the LLM provider %s", v.Person, name))
		return modelsDone{Done: "deleted"}, nil
	}
	return modelsDone{}, refusal{http.StatusBadRequest, "action is add, key, delete or choose"}
}
