package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gateway"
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
	for _, own := range []toolSpec{searchSpec, generateSpec, speechSpec} {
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

// SayInApp says text in chat id as person, runs the agent's turn as the app
// does, and waits for its end: for evals, which drive the real path of a
// chat without the API.
func (s *Server) SayInApp(ctx context.Context, person gateway.Person, token string, id int64, text string) (SaidInApp, error) {
	turn, _, err := s.startAppTurn(ctx, token, person, id, text, "")
	if err != nil {
		return SaidInApp{}, err
	}
	_, _, ch, stop := turn.listen()
	defer stop()
	for ch != nil {
		select {
		case <-ctx.Done():
			return SaidInApp{}, ctx.Err()
		case _, open := <-ch:
			if !open {
				ch = nil
			}
		}
	}
	turn.mu.Lock()
	final := turn.final
	turn.mu.Unlock()
	if final.Kind != "done" {
		why, _ := final.Data["error"].(string)
		return SaidInApp{}, errors.New("the turn failed: " + why)
	}
	out := SaidInApp{}
	out.Answer, _ = final.Data["text"].(string)
	out.Steps, _ = final.Data["steps"].(string)
	out.Next, _ = final.Data["next"].([]string)
	return out, nil
}
