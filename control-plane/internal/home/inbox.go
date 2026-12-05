package home

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
)

// The inbox: everything that waits for the person, in one place: the
// questions agents asked them, the changes theirs to approve or merge (or
// their own, waiting), and what is broken in their units and still is. The
// feed shows the same above its entries; the header counts it on every page.

// brokenFor is how far back the inbox looks for what is broken: older
// failures nobody fixed are in the feed, not in the way.
const brokenFor = 7 * 24 * time.Hour

// brokenKinds are the events whose failure is something to fix.
var brokenKinds = []string{events.KindPipeline, events.KindDeploy, events.KindAlert}

// stillBroken picks, from events newest first, those whose subject's
// newest event failed: a pipeline or deploy of a repo (a system stack's
// for root admins only), an alert that fired and was not resolved. A later
// success of the same subject clears it; something still running or
// waiting leaves the failure behind it out too, as someone works on it.
// A failure that names no repo (a unit's config that could not be read, a
// system stack's deploy recorded before they named theirs) is about the
// whole unit: any later success of its kind there clears it.
func stillBroken(es []events.Event, all bool) []events.Event {
	seen := map[string]bool{}
	worked := map[string]bool{} // kind and unit, with a success since
	var out []events.Event
	for _, e := range es {
		if e.Unit == "" && !all {
			continue // the platform's own: for root admins
		}
		failed := e.Status == events.StatusFailed || e.Status == events.StatusRefused
		unit := e.Kind + " " + e.Unit
		s := subject(e)
		first := !seen[s]
		seen[s] = true
		if !failed {
			worked[unit] = true
		}
		if !first || !failed || (e.Repo == "" && e.Kind != events.KindAlert && worked[unit]) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// stillWaiting picks, from questions newest first, at most n whose newest
// event waits: an answer (or a timeout) is a later event of the same key,
// and the question it ends stays in the feed as it was.
func stillWaiting(qs []events.Event, n int) []events.Event {
	seen := map[string]bool{}
	var out []events.Event
	for _, e := range qs {
		k, _, _ := strings.Cut(e.Key, "~")
		if k == "" {
			k = fmt.Sprint(e.ID)
		}
		first := !seen[k]
		seen[k] = true
		if first && e.Status == events.StatusWaiting && len(out) < n {
			out = append(out, e)
		}
	}
	return out
}

// subject is what an event is about, for stillBroken: an alert's firing
// (its key, without the ~n of what followed), else its kind's repo.
func subject(e events.Event) string {
	if e.Kind == events.KindAlert && e.Key != "" {
		k, _, _ := strings.Cut(e.Key, "~")
		return k
	}
	return e.Kind + " " + e.Unit + "/" + e.Repo
}

// broken reads what is broken for the person.
func (s *Server) broken(ctx context.Context, v events.Visibility) []events.Event {
	es, err := s.Events.List(ctx, events.Query{Visibility: v, Kinds: brokenKinds, Since: s.now().Add(-brokenFor), Limit: events.MaxTimeline})
	if err != nil {
		log.Printf("home: %s: broken: %v", v.Person, err)
		return nil
	}
	return stillBroken(es, v.All)
}

// inbox is the page of everything waiting for the person.
func (s *Server) inbox(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	p := feedPage{Who: v.Person, Domain: s.Domain, All: v.All, Now: s.now(), Inbox: true}
	s.waitingFor(r.Context(), v, &p, inboxChanges)
	s.render(w, "page", p)
}

// How many changes the feed shows above its entries, and the inbox.
const (
	feedChanges  = 10
	inboxChanges = 50
)
