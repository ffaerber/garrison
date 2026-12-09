package home

import (
	"context"
	"log"
	"net/http"
	"strconv"

	"garrison/control-plane/internal/events"
)

// Traces reads what agents did, turn by turn: events.Lazy.
type Traces interface {
	Traces(ctx context.Context, q events.TraceQuery) ([]events.Trace, error)
	Trace(ctx context.Context, id int64, v events.Visibility) (events.Trace, bool, error)
}

type agentGroup struct {
	Agent string         `json:"agent"` // unit/name
	Runs  []events.Trace `json:"runs"`
	More  bool           `json:"more"` // more than shown here
}

// perAgent is how many turns the Agents page shows of each agent.
const perAgent = 5

// groupTurns puts turns, newest first, by agent, in the order each agent
// last worked; with few, at most perAgent of each.
func groupTurns(list []events.Trace, few bool) []agentGroup {
	groups := []agentGroup{}
	at := map[string]int{}
	for _, t := range list {
		i, ok := at[t.Agent]
		if !ok {
			i = len(groups)
			at[t.Agent] = i
			groups = append(groups, agentGroup{Agent: t.Agent, Runs: []events.Trace{}})
		}
		g := &groups[i]
		if few && len(g.Runs) >= perAgent {
			g.More = true
			continue
		}
		g.Runs = append(g.Runs, t)
	}
	return groups
}

func (s *Server) apiTrace(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if t, ok := s.trace(w, r, v); ok {
		writeJSON(w, t)
	}
}

// trace reads the trace of the request's id, if v sees it; otherwise it
// answers 404, as for one that is not there.
func (s *Server) trace(w http.ResponseWriter, r *http.Request, v events.Visibility) (events.Trace, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return events.Trace{}, false
	}
	t, ok, err := s.Traces.Trace(r.Context(), id, v)
	if err != nil {
		log.Printf("home: trace %d: %v", id, err)
		http.Error(w, "This run cannot be read right now.", http.StatusServiceUnavailable)
		return t, false
	}
	if !ok || !v.SeesTrace(t) {
		http.NotFound(w, r)
		return t, false
	}
	return t, true
}
