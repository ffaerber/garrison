package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// FakeTools answer an eval's tool calls (garrison eval, internal/evals)
// instead of the gateway and this service's own tools: the agent sees its
// real tools, described as in production, but nothing real is read or
// changed, and every call is recorded by the fake.
type FakeTools interface {
	Call(ctx context.Context, agent, name string, args json.RawMessage) (text string, isError bool)
}

// fakeSpecs are the tools agent a sees in an eval: the gateway's it lists,
// with its skills', and this service's own it may use.
func fakeSpecs(a agents.Agent) []toolSpec {
	var out []toolSpec
	for _, sp := range gateway.SpecsFor(&a) {
		out = append(out, toolSpec{sp.Name, sp.Description, sp.InputSchema})
	}
	if len(a.Asks) > 0 {
		out = append(out, askSpec(a), findSpec)
	}
	for _, own := range []toolSpec{searchSpec, generateSpec, speechSpec, vmStartSpec, vmRunSpec, vmStopSpec} {
		if slices.Contains(a.Tools, own.Name) {
			out = append(out, own)
		}
	}
	if slices.Contains(a.Tools, GenerateMedia) {
		out = append(out, modelsSpec)
	}
	return out
}

// SaidInApp is what an agent answered a message in an app chat: as the
// app shows it, its steps, and the next steps it offered.
type SaidInApp struct {
	Answer string
	Steps  string
	Next   []string
}

// EvalRun is an eval's turn (internal/evals): the agent as the case's files
// define it, what it is told of its units, the fake that answers its tools,
// and sampling over the agent's own (a run's seed). It runs as a person's
// turn in the app does, in a sandbox of its own that is removed after, but
// touches nothing real and is not traced.
type EvalRun struct {
	Agent    agents.Agent
	UnitMD   string
	Fake     FakeTools
	Sampling agents.Sampling
}

// evalOf is the eval a run is, if it is one.
func evalOf(r sandbox.Run) *EvalRun {
	e, _ := r.Eval.(*EvalRun)
	return e
}

// evalSampling is an eval run's sampling over the agent's; none otherwise.
func evalSampling(r sandbox.Run) agents.Sampling {
	if e := evalOf(r); e != nil {
		return e.Sampling
	}
	return agents.Sampling{}
}

// staticUnits tell an eval's agent the case's unit.md.
type staticUnits string

func (u staticUnits) UnitMD(context.Context, string, string) (string, error) { return string(u), nil }
func (u staticUnits) PersonUnitsMD(context.Context, string) (string, error)  { return string(u), nil }

// evalTurns numbers eval turns, each a chat and a sandbox of its own.
var evalTurns atomic.Int64

// EvalTurn runs e: person says say in a new chat of the app, after history
// (the chat before), and the agent answers as it would there. Its sandbox
// is removed once it is done.
func (s *Server) EvalTurn(ctx context.Context, e EvalRun, person gateway.Person, history []Message, say string) (SaidInApp, error) {
	if s.Sandboxes == nil {
		return SaidInApp{}, errors.New("evals need sandboxes")
	}
	// An app chat, as hand-overs are held back in one (askedBack).
	key := fmt.Sprintf("%seval-%d", AppChatPrefix, evalTurns.Add(1))
	box := key + "\x00" + e.Agent.ID()
	defer s.Sandboxes.Drop(context.WithoutCancel(ctx), box)
	ctx, cancel := context.WithTimeout(ctx, s.turnTimeout(e.Agent))
	defer cancel()
	messages := append(slices.Clone(history), Message{Role: "user", Content: say})
	turn := &appTurn{}
	out := &appOut{turn: turn}
	run := sandbox.Run{StartedBy: "eval", Chain: []string{e.Agent.ID()}, Admin: person.Admin, Task: say, Eval: &e}
	msg := func(fresh bool) (string, []sandbox.Image) { return promptFrom(messages, fresh) }
	_, err := s.sandboxTurn(ctx, run, person.Name, key, box, e.Agent, msg, out)
	said := SaidInApp{Answer: out.answer(), Next: s.next.get(key)}
	turn.mu.Lock()
	said.Steps = turn.steps.String()
	turn.mu.Unlock()
	return said, err
}
