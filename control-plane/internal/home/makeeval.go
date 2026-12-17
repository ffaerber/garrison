package home

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/evals"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
)

// "Make this an eval" (docs/ideas.md, "Evals"): a person who sees an
// agent's turn proposes it as a case, with the tools' real answers, for
// what must hold of it to be written in the pull request. A turn in a unit
// may name what is private to the unit, so its case goes to the unit's own
// evals.yaml, which only its people see; garrison's own turns go to the
// agent's, in garrison/config.

// EvalProposer proposes the case as the person (gateway.Git).
type EvalProposer interface {
	File(ctx context.Context, org, repo, path string) (string, error)
	ProposeAs(ctx context.Context, as, org, repo string, files map[string]string, title, description, branch, note string) (gateway.Change, error)
}

// historyTurns is how many turns before it, of its chat, a case keeps as
// the chat before.
const historyTurns = 5

func (s *Server) apiMakeEval(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	t, ok := s.trace(w, r, v)
	if !ok {
		return
	}
	c, err := s.makeEval(r.Context(), v, t)
	if err != nil {
		apiFailed(w, err)
		return
	}
	writeJSON(w, c)
}

// makeEval proposes turn t as a case, as v's person.
func (s *Server) makeEval(ctx context.Context, v events.Visibility, t events.Trace) (gateway.Change, error) {
	if t.Status == "running" {
		return gateway.Change{}, refusal{http.StatusConflict, "the turn is still running: make it an eval once it has ended"}
	}
	org, path, unit := evalFileOf(t)
	if org == "" {
		return gateway.Change{}, refusal{http.StatusBadRequest, "this turn's agent has no place for cases"}
	}
	turns, err := s.chatBefore(ctx, v, t)
	if err != nil {
		log.Printf("home: eval of turn %d: %v", t.ID, err)
		return gateway.Change{}, refusal{http.StatusServiceUnavailable, "the turn cannot be read right now"}
	}
	recorded, err := evals.Record(turns, t.ID)
	if err != nil {
		return gateway.Change{}, err
	}
	file, err := s.Evals.File(ctx, org, gateway.ConfigRepo, path)
	if err != nil {
		log.Printf("home: eval of turn %d: %s/config/%s: %v", t.ID, org, path, err)
		return gateway.Change{}, refusal{http.StatusServiceUnavailable, fmt.Sprintf("%s of %s/config cannot be read right now", path, org)}
	}
	updated, err := evals.AddCase(file, recorded, unit)
	if err != nil {
		return gateway.Change{}, refusal{http.StatusConflict, err.Error()}
	}
	title := fmt.Sprintf("An eval of %s, from its turn %d", t.Agent, t.ID)
	body := fmt.Sprintf("%s made this case of %s from turn %d (%s): what %s said, the chat before, what the agent was told and each tool's real answer.\n\n"+
		"Before merging, write under its `expect` what must hold of the turn: as recorded, it expects only the calls that changed something, and an answer. "+
		"The check `garrison/evals` then runs it on this pull request.", v.Person, t.Agent, t.ID, t.Status, t.Person)
	c, err := s.Evals.ProposeAs(ctx, v.Person, org, gateway.ConfigRepo, map[string]string{path: updated}, title, body,
		fmt.Sprintf("%seval-%d", gateway.ChangeBranch, t.ID), "")
	if err != nil {
		log.Printf("home: %s: eval of turn %d: %v", v.Person, t.ID, err)
		return gateway.Change{}, refusal{http.StatusForbidden, err.Error()}
	}
	return c, nil // the feed has it from the Git server, as every change
}

// evalFileOf is where a case of turn t goes: the unit's own evals.yaml
// (unit true), or the agent's in garrison/config for garrison's turns.
func evalFileOf(t events.Trace) (org, path string, unit bool) {
	u, name, ok := strings.Cut(t.Agent, "/")
	if !ok || name == "" {
		return "", "", false
	}
	if t.Unit != "" && t.Unit != agents.PlatformUnit {
		return t.Unit, evals.UnitFile, true
	}
	if u != agents.PlatformUnit {
		return u, evals.UnitFile, true
	}
	return agents.PlatformUnit, agents.Dir + "/" + name + "/" + evals.File, false
}

// chatBefore is t with up to historyTurns turns before it of its chat,
// the same agent and person, each with its steps, oldest first, as
// evals.Record reads them.
func (s *Server) chatBefore(ctx context.Context, v events.Visibility, t events.Trace) ([]evals.Turn, error) {
	all := []events.Trace{t}
	if t.Chat != "" && t.Parent == 0 {
		list, err := s.Traces.Traces(ctx, events.TraceQuery{Visibility: v, Agent: t.Agent, Limit: 200})
		if err != nil {
			return nil, err
		}
		var ids []int64
		for _, e := range list {
			if e.ID < t.ID && e.Chat == t.Chat && e.Person == t.Person && len(ids) < historyTurns {
				ids = append(ids, e.ID) // newest first
			}
		}
		for _, id := range ids {
			e, ok, err := s.Traces.Trace(ctx, id, v)
			if err != nil {
				return nil, err
			}
			if ok && e.Parent == 0 {
				all = append(all, e)
			}
		}
	}
	slices.SortFunc(all, func(a, b events.Trace) int { return int(a.ID - b.ID) })
	var out []evals.Turn
	for _, e := range all {
		// The same fields, by their JSON names.
		raw, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		var turn evals.Turn
		if err := json.Unmarshal(raw, &turn); err != nil {
			return nil, err
		}
		out = append(out, turn)
	}
	return out, nil
}
