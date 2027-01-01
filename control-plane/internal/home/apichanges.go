package home

// The inbox and the changes, for the API: what waits for the person, and
// approving and merging a change as them (the Git server decides whether they may).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
)

// inboxJSON is what /v1/inbox answers.
type inboxJSON struct {
	Questions []events.Event `json:"questions"` // agents asked the person, still open
	Changes   []changeJSON   `json:"changes"`   // theirs to approve or merge, or their own, waiting
	Broken    []events.Event `json:"broken"`    // what failed last in their units, and still does
}

// changeJSON is a change, a pull request, as the API tells it.
type changeJSON struct {
	Unit       string      `json:"unit"`
	Repo       string      `json:"repo"`
	Number     int         `json:"number"`
	Title      string      `json:"title"`
	Body       string      `json:"body"`
	Author     string      `json:"author"`
	Via        string      `json:"via,omitempty"` // the author's program that proposed it from outside
	Base       string      `json:"base"`
	URL        string      `json:"url"`
	Created    time.Time   `json:"created"`
	Files      []fileJSON  `json:"files"`
	Approvals  []string    `json:"approvals"`
	Checks     []checkJSON `json:"checks"`
	Merged     bool        `json:"merged"`
	Closed     bool        `json:"closed"`
	NoApproval bool        `json:"no_approval"`
	Mine       bool        `json:"mine"`
	Approved   bool        `json:"approved"`
	Auto       string      `json:"auto,omitempty"`   // whom it is merged for by itself once it is green
	Review     string      `json:"review,omitempty"` // an agent's, of a change from outside: failure where a person decides
	Building   bool        `json:"building"`         // its build has not ended: merging it now waits for that
	Deploys    bool        `json:"deploys"`          // merging it deploys something
	Waits      string      `json:"waits"`            // what it waits for, in a sentence, from the person's side
}

type fileJSON struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	What   string `json:"what"` // what the file is for, in plain words
}

type checkJSON struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

func changeOf(c changes.Card) changeJSON {
	j := changeJSON{Unit: c.Unit, Repo: c.Repo, Number: c.Number, Title: c.Title, Body: c.Body, Author: c.Author, Via: c.Via, Base: c.Base,
		URL: c.URL, Created: c.Created, Approvals: c.Approvals, Merged: c.Merged, Closed: c.Closed, NoApproval: c.NoApproval,
		Mine: c.Mine, Approved: c.Approved, Auto: c.Auto, Review: c.Review, Building: c.Building, Deploys: c.Deploys(), Waits: c.Waits(), Files: []fileJSON{}, Checks: []checkJSON{}}
	if j.Approvals == nil {
		j.Approvals = []string{}
	}
	for _, f := range c.Files {
		j.Files = append(j.Files, fileJSON{f.Path, f.Status, f.What(c.Repo)})
	}
	for _, k := range c.Checks {
		j.Checks = append(j.Checks, checkJSON{k.Name, k.State, k.Detail})
	}
	return j
}

func (s *Server) apiInbox(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	in := inboxJSON{Questions: []events.Event{}, Broken: []events.Event{}, Changes: []changeJSON{}}
	qs, _ := s.Events.List(r.Context(), events.Query{Visibility: v, Kinds: []string{events.KindQuestion}, Actor: v.Person, Limit: 200})
	in.Questions = append(in.Questions, stillWaiting(qs, 20)...)
	in.Broken = append(in.Broken, s.broken(r.Context(), v)...)
	if s.Changes != nil {
		// The inbox waits for the changes a few seconds at most: what
		// agents ask is answered either way.
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		cards, err := s.Changes.Waiting(ctx, v.Person, inboxChanges)
		cancel()
		if err != nil {
			log.Printf("home: %s: waiting changes: %v", v.Person, err)
		}
		for _, c := range cards {
			in.Changes = append(in.Changes, changeOf(c))
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, in)
}

// apiError answers an error as JSON: {"error": "..."}.
func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, map[string]string{"error": msg})
}

// apiChangeAnswer answers the change as it is now, or why it cannot be read.
func (s *Server) apiChangeAnswer(w http.ResponseWriter, r *http.Request, v events.Visibility, ns, repo string, n int) {
	c, err := s.Changes.Card(r.Context(), v.Person, ns, repo, n)
	if err != nil {
		// Not there and not theirs to read look the same.
		if errors.Is(err, changes.ErrForbidden) || strings.Contains(err.Error(), " 404 ") {
			apiError(w, http.StatusNotFound, "no such change")
			return
		}
		log.Printf("home: api: %s: change %s/%s#%d: %v", v.Person, ns, repo, n, err)
		apiError(w, http.StatusServiceUnavailable, "the change cannot be read right now; try again")
		return
	}
	writeJSON(w, changeOf(c))
}

func (s *Server) apiChange(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	ns, repo, n, ok := cardArgs(r)
	if !ok {
		apiError(w, http.StatusNotFound, "no such change")
		return
	}
	s.apiChangeAnswer(w, r, v, ns, repo, n)
}

// MaxDiffLines is how many lines of a change's diff the app is sent.
const MaxDiffLines = 3000

// apiChangeDiff: GET /v1/changes/{ns}/{repo}/{n}/diff: what the change
// does, file by file and line by line, read as the person.
func (s *Server) apiChangeDiff(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	ns, repo, n, ok := cardArgs(r)
	if !ok {
		apiError(w, http.StatusNotFound, "no such change")
		return
	}
	raw, err := s.Changes.Diff(r.Context(), v.Person, ns, repo, n)
	if err != nil {
		if errors.Is(err, changes.ErrForbidden) || strings.Contains(err.Error(), " 404 ") {
			apiError(w, http.StatusNotFound, "no such change")
			return
		}
		log.Printf("home: api: %s: diff of %s/%s#%d: %v", v.Person, ns, repo, n, err)
		apiError(w, http.StatusServiceUnavailable, "the change cannot be read right now; try again")
		return
	}
	writeJSON(w, struct {
		Files []changes.DiffFile `json:"files"`
	}{changes.ParseDiff(raw, MaxDiffLines)})
}

// apiAct approves or merges a change as the person, or both, and answers
// the change as it is then; 409 with the reason in plain words if the Git server
// refuses.
func (s *Server) apiAct(action string) handler {
	return func(w http.ResponseWriter, r *http.Request, v events.Visibility) {
		ns, repo, n, ok := cardArgs(r)
		if !ok {
			apiError(w, http.StatusNotFound, "no such change")
			return
		}
		ctx := r.Context()
		approved := fmt.Sprintf("%s approved %s/%s#%d in the app", v.Person, ns, repo, n)
		merged := fmt.Sprintf("%s merged %s/%s#%d in the app", v.Person, ns, repo, n)
		// whenGreen takes a merge that only a running build holds back: it is
		// merged for the person once that passed.
		whenGreen := func(err error) error {
			if err == nil || !strings.HasSuffix(err.Error(), "cannot be merged: "+gitserver.NotEnded) {
				return err
			}
			if err := s.Changes.WhenGreen(ctx, v.Person, ns, repo, n, true); err != nil {
				return err
			}
			merged = fmt.Sprintf("%s has %s/%s#%d merged once its build passed", v.Person, ns, repo, n)
			return nil
		}
		var err error
		switch action {
		case "approve":
			if err = s.Changes.Approve(ctx, v.Person, ns, repo, n); err == nil {
				s.record(r, ns, repo, n, v.Person, approved)
			}
		case "merge":
			if err = whenGreen(s.Changes.Merge(ctx, v.Person, ns, repo, n)); err == nil {
				s.record(r, ns, repo, n, v.Person, merged)
			}
		case "hold":
			if err = s.Changes.WhenGreen(ctx, v.Person, ns, repo, n, false); err == nil {
				s.record(r, ns, repo, n, v.Person, fmt.Sprintf("%s no longer has %s/%s#%d merged by itself", v.Person, ns, repo, n))
			}
		case "approve-and-merge":
			if err = s.Changes.Approve(ctx, v.Person, ns, repo, n); err != nil {
				break
			}
			s.record(r, ns, repo, n, v.Person, approved)
			if err = whenGreen(s.mergeSoon(ctx, v.Person, ns, repo, n)); err == nil {
				s.record(r, ns, repo, n, v.Person, merged)
			} else {
				err = fmt.Errorf("approved, not merged yet: %s Merge it once it can be", changes.Plain(err))
				apiError(w, http.StatusConflict, err.Error())
				return
			}
		}
		if err != nil {
			log.Printf("home: api: %s: %s %s/%s#%d: %v", v.Person, action, ns, repo, n, err)
			apiError(w, http.StatusConflict, changes.Plain(err))
			return
		}
		s.apiChangeAnswer(w, r, v, ns, repo, n)
	}
}
