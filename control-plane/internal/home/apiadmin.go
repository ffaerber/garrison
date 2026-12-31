package home

// The API's routes for the front end's other pages: units and who decides
// in them, snapshots of apps, what agents did, people and their links,
// secrets, and the LLM providers and models. Each calls its action
// (actions.go); what is done through them is recorded as done "in the
// app".

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/secrets"
)

// inApp ends the titles of what is done through the API.
const inApp = " in the app"

// readJSON reads the request's body, at most limit bytes, into v; on an
// error it answers and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, "the request is too long")
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		apiError(w, http.StatusBadRequest, "the body is not the JSON this route takes: "+err.Error())
		return false
	}
	return true
}

// apiFailed answers an action's error, with its status.
func apiFailed(w http.ResponseWriter, err error) {
	apiError(w, statusOf(err), err.Error())
}

// unitJSON is a unit's page, or the person's units (Unit "").
type unitJSON struct {
	Unit     string `json:"unit,omitempty"`
	Markdown string `json:"markdown"` // unit.md, as the person may see it
	HTML     string `json:"html"`     // the same as HTML, every text escaped
	// Who decides there, agents or people, and whether the person may
	// switch it; empty on the list.
	Decide    string `json:"decide,omitempty"`
	MayDecide bool   `json:"may_decide"`
}

func (s *Server) apiUnit(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	unit := r.PathValue("unit")
	var md string
	var err error
	if unit == "" {
		md, err = s.Units.PersonUnitsMD(r.Context(), v.Person)
	} else if !unitPath.MatchString(unit) {
		err = ErrUnitHidden
	} else {
		md, err = s.Units.UnitMD(r.Context(), unit, v.Person)
	}
	switch {
	case errors.Is(err, ErrUnitHidden):
		apiError(w, http.StatusNotFound, "no such unit")
		return
	case err != nil:
		log.Printf("home: api: unit.md %q for %s: %v", unit, v.Person, err)
		apiError(w, http.StatusServiceUnavailable, "it cannot be read right now: "+err.Error())
		return
	}
	u := unitJSON{Unit: unit, Markdown: md, HTML: string(renderMD(md))}
	if unit != "" && s.Autonomy != nil {
		if a, err := s.Autonomy.Autonomy(r.Context(), unit); err == nil {
			u.Decide = a.Decide
			u.MayDecide, _ = s.Autonomy.MayDecide(r.Context(), unit, v.Person)
		}
	}
	writeJSON(w, u)
}

func (s *Server) apiDecide(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Decide string `json:"decide"`
	}
	if !readJSON(w, r, 4<<10, &in) {
		return
	}
	n, err := s.setDecide(r.Context(), v, r.PathValue("unit"), in.Decide)
	if err != nil {
		apiFailed(w, err)
		return
	}
	// Back to people is done at once; to the agents is a change to approve.
	writeJSON(w, map[string]any{"decide": in.Decide, "change": n, "done": n == 0})
}

func (s *Server) apiSnapshot(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	msg, err := s.takeSnapshot(r.Context(), v, r.PathValue("unit"), r.PathValue("stack"))
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]string{"message": msg})
}

func (s *Server) apiAgents(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	q := events.TraceQuery{Visibility: v, Limit: 200}
	if a := r.URL.Query().Get("agent"); a != "" {
		q.Agent, q.Limit = a, 100
	}
	list, err := s.Traces.Traces(r.Context(), q)
	if err != nil {
		log.Printf("home: api: traces: %v", err)
		apiError(w, http.StatusServiceUnavailable, "what the agents did cannot be read right now")
		return
	}
	writeJSON(w, groupTurns(list, q.Agent == ""))
}

// peopleJSON is the People page: everyone (for root admins), the units
// the person may invite into, and the open links they see.
type peopleJSON struct {
	Root    bool         `json:"root"`
	Units   []string     `json:"units"`
	People  []personJSON `json:"people"`
	Invites []inviteJSON `json:"invites"`
}

type personJSON struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Root     bool   `json:"root"`
	Enabled  bool   `json:"enabled"`
}

type inviteJSON struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"` // new or reset
	Unit     string `json:"unit,omitempty"`
	Role     string `json:"role,omitempty"`
	Username string `json:"username,omitempty"`
	Note     string `json:"note,omitempty"`
	By       string `json:"by"`
	At       string `json:"at"`
	Expires  string `json:"expires"`
}

func (s *Server) apiPeople(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	pv, err := s.peopleView(r.Context(), v)
	if err != nil {
		log.Printf("home: api: people: %v", err)
		apiError(w, http.StatusServiceUnavailable, "the people cannot be listed right now; try again")
		return
	}
	out := peopleJSON{Root: pv.Root, Units: append([]string{}, pv.Units...), People: []personJSON{}, Invites: []inviteJSON{}}
	for _, p := range pv.People {
		out.People = append(out.People, personJSON{p.Username, p.Email, p.Root, p.Enabled})
	}
	for _, in := range pv.Invites {
		out.Invites = append(out.Invites, inviteJSON{ID: in.ID, Kind: in.Kind, Unit: in.Unit, Role: in.Role, Username: in.Username,
			Note: in.Note, By: in.By, At: in.At.UTC().Format("2006-01-02T15:04:05Z"), Expires: in.Invite.Expires.UTC().Format("2006-01-02T15:04:05Z")})
	}
	writeJSON(w, out)
}

// linkJSON is a link just made, which the person sends by hand: shown
// once, never again.
type linkJSON struct {
	Link string `json:"link"`
	For  string `json:"for"`
}

func (s *Server) apiInvite(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Unit string `json:"unit"`
		Role string `json:"role"`
		Note string `json:"note"`
	}
	if !readJSON(w, r, 16<<10, &in) {
		return
	}
	link, what, err := s.invite(r.Context(), v, strings.TrimSpace(in.Unit), in.Role, strings.TrimSpace(in.Note))
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, linkJSON{link, what})
}

func (s *Server) apiReset(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	link, what, err := s.resetLink(r.Context(), v, r.PathValue("username"))
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, linkJSON{link, what})
}

func (s *Server) apiRevoke(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusNotFound, "There is no such open link.")
		return
	}
	if err := s.revoke(r.Context(), v, id); err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, map[string]bool{"revoked": true})
}

// secretsJSON is a unit's secrets, by name only: a value is never read
// back. Units are those whose secrets the person manages.
type secretsJSON struct {
	Units []string `json:"units"`
	NS    string   `json:"ns"`
	Names []string `json:"names"`
}

func (s *Server) apiSecrets(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	view, err := s.secretsView(r.Context(), v.Person, r.URL.Query().Get("ns"))
	if err != nil {
		log.Printf("home: api: secrets of %s: %v", v.Person, err)
		apiError(w, http.StatusServiceUnavailable, "the secrets cannot be listed right now; try again")
		return
	}
	writeJSON(w, secretsJSON{Units: append([]string{}, view.Units...), NS: view.NS, Names: append([]string{}, view.Names...)})
}

// apiSecret sets (action set, login or apikey) or deletes a secret.
func (s *Server) apiSecret(action string) handler {
	return func(w http.ResponseWriter, r *http.Request, v events.Visibility) {
		var in secretInput
		if action != "delete" && !readJSON(w, r, secrets.MaxValue+16<<10, &in) {
			return
		}
		in.Action, in.Name = action, r.PathValue("name")
		name, done, err := s.changeSecret(r.Context(), v, r.PathValue("ns"), in)
		if err != nil {
			apiFailed(w, err)
			return
		}
		writeJSON(w, map[string]string{"name": name, "done": done})
	}
}

// modelsJSON is the Models page, for root admins.
type modelsJSON struct {
	None      bool                `json:"none"` // garrison's config has no providers yet
	Default   string              `json:"default"`
	Sees      string              `json:"sees"` // the model that looks at pictures; empty: none
	Providers []providerJSON      `json:"providers"`
	Offered   map[string][]string `json:"offered"` // provider: the models agents may use, <provider>/<model>
	Enabled   []string            `json:"enabled"` // of those, the ones turned on
	Agents    []agentModelJSON    `json:"agents"`
	ModelsURL string              `json:"models_url"` // models.yaml in the Git server, where models are turned on
}

type providerJSON struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Include []string `json:"include"`
	Key     bool     `json:"key"`     // a key is stored here
	Enabled int      `json:"enabled"` // of its models
	Total   int      `json:"total"`
	Default bool     `json:"default"` // the default model is one of its
	Pending bool     `json:"pending"` // its key is saved, its change not merged yet
}

type agentModelJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Model       string `json:"model"` // "" for the default
}

func (s *Server) apiModels(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !v.All {
		apiError(w, http.StatusForbidden, "only root admins manage the LLM providers")
		return
	}
	view, err := s.modelsView(r.Context())
	if err != nil {
		log.Printf("home: api: models: %v", err)
		apiError(w, http.StatusServiceUnavailable, "the providers cannot be listed right now; try again")
		return
	}
	out := modelsJSON{None: view.None, Default: view.Default, Sees: view.Sees, Providers: []providerJSON{}, Offered: map[string][]string{},
		Enabled: []string{}, Agents: []agentModelJSON{}, ModelsURL: view.ModelsURL}
	for _, p := range view.Providers {
		out.Providers = append(out.Providers, providerJSON{p.Name, p.URL, append([]string{}, p.Include...), p.Key, p.Enabled, p.Total, p.Default, p.Pending})
	}
	for _, g := range view.Groups {
		for _, m := range g.Models {
			out.Offered[g.Provider] = append(out.Offered[g.Provider], m.ID)
			if m.Enabled {
				out.Enabled = append(out.Enabled, m.ID)
			}
		}
	}
	for _, a := range view.Agents {
		out.Agents = append(out.Agents, agentModelJSON{a.Name, a.Description, a.Model})
	}
	writeJSON(w, out)
}

// apiModelsDo does action on the providers and models.
func (s *Server) apiModelsDo(action string) handler {
	return func(w http.ResponseWriter, r *http.Request, v events.Visibility) {
		in := modelsInput{Action: action, Name: r.PathValue("name")}
		if action != "delete" {
			var body struct {
				Name    string            `json:"name"`
				URL     string            `json:"url"`
				Key     string            `json:"key"`
				Include []string          `json:"include"`
				Default string            `json:"default"`
				Sees    *string           `json:"sees"`
				Agents  map[string]string `json:"agents"`
			}
			if !readJSON(w, r, secrets.MaxValue+16<<10, &body) {
				return
			}
			if action == "add" {
				in.Name = strings.TrimSpace(body.Name)
			}
			in.URL, in.Key, in.Include = strings.TrimSpace(body.URL), strings.TrimSpace(body.Key), body.Include
			in.Default, in.Choose = strings.TrimSpace(body.Default), body.Agents
			in.Sees = body.Sees
			if in.Choose == nil {
				in.Choose = map[string]string{}
			}
		}
		done, err := s.changeModels(r.Context(), v, in)
		if err != nil {
			apiFailed(w, err)
			return
		}
		writeJSON(w, done)
	}
}
