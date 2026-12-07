package home

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/secrets"
)

// Secrets is what the secrets page needs (secrets.Store): it writes
// values, and never reads one back.
type Secrets interface {
	Units(ctx context.Context, person string) ([]string, error)
	May(ctx context.Context, ns, person string) (bool, error)
	Names(ctx context.Context, ns string) ([]string, error)
	Set(ctx context.Context, ns, name, value, person string) error
	Delete(ctx context.Context, ns, name, person string) error
}

// secretsView is the secrets page: the units whose secrets the person
// manages, and the names of the one shown.
type secretsView struct {
	Units  []string
	NS     string
	Names  []string
	Name   string // the name the form had, after an error
	Notice string
	Error  string
}

func (s *Server) secretsView(ctx context.Context, person, ns string) (*secretsView, error) {
	v := &secretsView{}
	nss, err := s.Secrets.Units(ctx, person)
	if err != nil {
		return nil, err
	}
	v.Units = nss
	if len(nss) == 0 {
		return v, nil
	}
	if !slices.Contains(nss, ns) {
		ns = nss[0]
	}
	v.NS = ns
	v.Names, err = s.Secrets.Names(ctx, ns)
	return v, err
}

func (s *Server) secretsPage(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if s.Secrets == nil {
		http.NotFound(w, r)
		return
	}
	view, err := s.secretsView(r.Context(), v.Person, r.URL.Query().Get("ns"))
	if err != nil {
		log.Printf("home: secrets of %s: %v", v.Person, err)
		http.Error(w, "the secrets cannot be listed right now; try again", http.StatusServiceUnavailable)
		return
	}
	// What was just done, from the redirect after it: only names that can
	// be secrets are shown.
	if name := r.URL.Query().Get("name"); secrets.Name.MatchString(name) {
		switch r.URL.Query().Get("done") {
		case "set":
			view.Notice = fmt.Sprintf("Saved %s. Apps that use it get the new value as they redeploy, in a minute.", name)
		case "deleted":
			view.Notice = fmt.Sprintf("Deleted %s.", name)
		}
	}
	s.render(w, "page", feedPage{Who: v.Person, Domain: s.Domain, All: v.All, Now: s.now(), Secrets: view})
}

// secretsPost sets or deletes a secret: action=set with name and value, or
// action=delete with name.
func (s *Server) secretsPost(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if s.Secrets == nil {
		http.NotFound(w, r)
		return
	}
	// Apps live on the installation's subdomains, the same site as the
	// dashboard, so the sign-in's cookie comes along with a form any of
	// them posts here: only the dashboard's own pages may post.
	if r.Header.Get("Origin") != "https://"+s.Domain {
		http.Error(w, "this form is only taken from the dashboard's own page", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, secrets.MaxValue+16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the value is too long", http.StatusRequestEntityTooLarge)
		return
	}
	ns, f := r.PathValue("ns"), r.PostForm
	in := secretInput{Action: f.Get("action"), Name: f.Get("name"), Value: f.Get("value"), Login: f.Get("login"), Site: f.Get("site"),
		Username: f.Get("username"), Password: f.Get("password"), Key: f.Get("key"), Header: f.Get("header")}
	name, done, err := s.changeSecret(r.Context(), v, ns, in, "")
	if err != nil {
		status := statusOf(err)
		view, verr := s.secretsView(r.Context(), v.Person, ns)
		if verr != nil {
			http.Error(w, err.Error(), status)
			return
		}
		view.Error, view.Name = err.Error(), name
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		s.render(w, "page", feedPage{Who: v.Person, Domain: s.Domain, All: v.All, Now: s.now(), Secrets: view})
		return
	}
	http.Redirect(w, r, "/secrets?"+url.Values{"ns": {ns}, "done": {done}, "name": {name}}.Encode(), http.StatusSeeOther)
}

// secretInput is what a person sets: action set (Name, Value), login (a
// site's login: Login, Site, Username, Password), apikey (a service's
// key: Key, Site, Header, Value) or delete (Name).
type secretInput struct {
	Action   string `json:"-"`
	Name     string `json:"-"`
	Value    string `json:"value"`
	Login    string `json:"login"`
	Site     string `json:"site"`
	Username string `json:"username"`
	Password string `json:"password"`
	Key      string `json:"key"`
	Header   string `json:"header"`
}

// changeSecret does in to the secrets of ns, as v; it gives the secret's
// name and what was done (set or deleted). where says where it was done,
// e.g. " in the app".
func (s *Server) changeSecret(ctx context.Context, v events.Visibility, ns string, in secretInput, where string) (string, string, error) {
	if s.Secrets == nil {
		return "", "", refusal{http.StatusNotFound, "there are no secrets here"}
	}
	name := in.Name
	var err error
	var done, title string
	switch in.Action {
	case "set":
		err = s.Secrets.Set(ctx, ns, name, in.Value, v.Person)
		done, title = "set", fmt.Sprintf("%s set the secret %s of %s", v.Person, name, ns)
	case "login":
		// A site's login: secret login-<name>, typed into the site's pages
		// by the gateway's browser for the agents logins.yaml names.
		name = secrets.LoginPrefix + in.Login
		var value string
		if !secrets.LoginName.MatchString(in.Login) {
			err = fmt.Errorf("%w: a login's name is lowercase letters, digits and dashes, at most 26", secrets.ErrInvalid)
		} else if value, err = secrets.NewLogin(in.Site, in.Username, in.Password); err == nil {
			err = s.Secrets.Set(ctx, ns, name, value, v.Person)
		}
		done, title = "set", fmt.Sprintf("%s set the login %s of %s", v.Person, in.Login, ns)
	case "apikey":
		// A service's API key: secret apikey-<name>, which the agent
		// service adds to the requests of the agents apikeys.yaml names.
		name = secrets.APIKeyPrefix + in.Key
		var value string
		if !secrets.APIKeyName.MatchString(in.Key) {
			err = fmt.Errorf("%w: a key's name is lowercase letters, digits and dashes, at most 26", secrets.ErrInvalid)
		} else if value, err = secrets.NewAPIKey(in.Site, in.Header, in.Value); err == nil {
			err = s.Secrets.Set(ctx, ns, name, value, v.Person)
		}
		done, title = "set", fmt.Sprintf("%s set the API key %s of %s", v.Person, in.Key, ns)
	case "delete":
		err = s.Secrets.Delete(ctx, ns, name, v.Person)
		done, title = "deleted", fmt.Sprintf("%s deleted the secret %s of %s", v.Person, name, ns)
	default:
		return name, "", refusal{http.StatusBadRequest, "action is set, login, apikey or delete"}
	}
	if err != nil {
		if statusOf(err) == http.StatusServiceUnavailable {
			log.Printf("home: %s: %s %s/%s: %v", v.Person, in.Action, ns, name, err)
		}
		return name, "", err
	}
	s.Events.Record(ctx, events.Event{Source: events.SourceHome, Kind: events.KindSecret, Status: events.StatusOK,
		Unit: ns, Repo: secrets.ConfigRepo, Audience: events.AudienceMembers, Actor: v.Person, StartedBy: v.Person, Title: title + where,
		Link: "https://" + s.Domain + "/secrets?ns=" + url.QueryEscape(ns)})
	return name, done, nil
}
