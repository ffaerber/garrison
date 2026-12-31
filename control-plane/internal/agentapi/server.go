// Package agentapi is the agent service: the app's chats with the agents
// (appchat.go), which the API passes on with the person's Keycloak token,
// the routines, and the agents asking each other. Each agent is
// <unit>/<agent>, read from garrison/config with the unit's grants; a chat
// with it runs the agent's loop here: the LLM with the agent's prompt and
// its tools from the gateway, which act as the person chatting. Only this
// service holds the LLM key.
//
// With sandboxes, each chat with an agent runs in a container of its own:
// Pi, the agent harness, with a workspace kept between turns (sandbox.go).
// Without, the loop runs in this process.
package agentapi

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/textcut"
	"garrison/control-plane/internal/vms"
)

// Agents finds the agents defined in the units' config repos.
type Agents interface {
	All(ctx context.Context) ([]agents.Agent, error)
	Get(ctx context.Context, id string) (agents.Agent, bool, error)
}

// Server is the agent service: the app's chats (/app/...), and the
// sandboxes' API (SandboxHandler).
type Server struct {
	Agents       Agents
	Verifier     gateway.Verifier
	NoteKey      string  // signs the note of who asked (gateway.NoteKey)
	LLM          *LLM    // the LLM when Models is nil
	Eyes         *LLM    // looks at pictures in a test, in place of the model chosen (Models.Sees)
	Models       *Models // the providers and models of garrison's config; nil: LLM and DefaultModel
	Gateway      *Gateway
	Domain       string
	DefaultModel string // the LLM model of agents that name none, and of a client's own tasks
	MaxRounds    int    // tool rounds per turn; 0: 25
	TurnTimeout  time.Duration
	Sandboxes    *sandbox.Manager // nil: every turn runs in this process
	MaxToolCalls int              // tool calls per turn in a sandbox; 0: 200
	Images       *Images          // the images of agents with packages; nil: every sandbox runs the Manager's
	Sessions     events.Sessions  // the sandboxes' sessions, kept outside them; nil: only in their volumes
	GitProxy     *GitProxy        // Git for the sandboxes; nil: none
	Git          *gateway.Git     // who may use an agent (visible); nil: everyone
	// Media reads the units' configs for their media library (the
	// share media), which their sandboxes get at /data/media; nil: none.
	Media      MediaFiles
	DataRoot   string // where the units' datasets are on the host; render.DefaultDataRoot if empty
	mediaCache mediaCache
	// ComfyUI, if set with Styles, makes pictures and videos for
	// generate_media; Styles reads the projects' styles as the person.
	ComfyUI *ComfyUI
	// Speech, if set with Styles, is generate_speech: the installation's
	// text-to-speech service; the project's narration.yaml names the voice.
	Speech *Speech
	// Traces, if set, records each turn's trace (thinking, tool calls and
	// results) for the dashboard's agent pages.
	Traces events.Tracer
	// Search, if set, is web_search: the installation's SearXNG.
	Search *Search
	// VMs, if set, are the agents' throwaway VMs (vm_start, vm_run,
	// vm_stop), whose commands reach the internet through VMProxy, the
	// internet proxy as the VMs reach it.
	VMs       *vms.Manager
	VMProxy   string
	Styles    StyleReader
	outputs   outputs
	Poster    Poster        // posts answers no message waits for; nil: none
	Units     UnitDescriber // unit.md for each turn; nil: none
	sent      sentUnits
	next      nextSteps
	askedApp  sync.Map        // by chat and unit: whichApp had the person asked, and their answer is awaited
	lastAsked sync.Map        // by chat: the answer of its last turn, if it asked the person something
	Events    events.Recorder // the feed, which gets the routines' runs; nil: none
	Questions *Questions      // what routines asked people (ask_person); nil: they cannot ask
	// Chats are the app's chats, whose turns run here (appchat.go); nil:
	// none.
	Chats    events.Chats
	appRuns  appTurns
	stopping atomic.Bool // the service is stopping (Stop)

	// MergeWaits keeps the merges that wait for their checks, told after a
	// restart; nil: not kept. merging are those waited for now, by change
	// and commit.
	MergeWaits MergeWaits
	merging    sync.Map
	// Feed is where a change's builds, deploys and alerts are read from
	// (follow.go); nil: changes are not followed. following are those
	// followed now, by change, each with who goes on with it; told are the
	// commits whose failed build an agent was told of.
	Feed      FeedReader
	following sync.Map
	told      sync.Map
	// turnCounts count the turns and the problems they ended with
	// (metrics.go), for /metrics.
	turnCounts turnMetrics
}

// route is the LLM, and the model's name there, for what an agent names as
// its model ("" the default), and the model's full id.
func (s *Server) route(ctx context.Context, agent, model string) (*LLM, string, string) {
	if s.Models != nil {
		return s.Models.Route(ctx, agent, model)
	}
	if model == "" {
		model = s.DefaultModel
	}
	return s.LLM, model, model
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/agents", s.appAgents)
	mux.HandleFunc("POST /app/chats/{id}/messages", s.appSay)
	mux.HandleFunc("GET /app/chats/{id}/turn", s.appFollow)
	mux.HandleFunc("GET /internal/running", s.running)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	return mux
}

// running lists the agents working now (sandbox.Manager.Turns), for the
// dashboard, which shows each person what they may see. Only with the
// service key, which the dashboard derives as the gateway does: who works
// for whom is not for everyone who reaches this port.
func (s *Server) running(w http.ResponseWriter, r *http.Request) {
	if s.Gateway == nil || s.Gateway.ServiceKey == "" ||
		!hmac.Equal([]byte(r.Header.Get(gateway.ServiceHeader)), []byte(s.Gateway.ServiceKey)) {
		http.Error(w, "only for Garrison's own services", http.StatusForbidden)
		return
	}
	list := []sandbox.Running{}
	if s.Sandboxes != nil {
		list = s.Sandboxes.Turns()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

// turnTimeout is how long a turn of a may take: its agent.yaml's turn, else
// the service's.
func (s *Server) turnTimeout(a agents.Agent) time.Duration {
	if a.Turn > 0 {
		return a.Turn
	}
	if s.TurnTimeout > 0 {
		return s.TurnTimeout
	}
	return 10 * time.Minute
}

// turn runs one turn of the agent: the LLM answers, calling the agent's
// tools as the person, until it answers without a tool call. It returns
// the number of tool calls.
func (s *Server) turn(ctx context.Context, note string, a agents.Agent, incoming []Message, out output) (int, error) {
	a.Internet = agents.Internet{} // without a sandbox, there is none
	messages := []Message{{Role: "system", Content: agents.System(a, s.Domain)}}
	for _, m := range incoming {
		switch m.Role {
		case "system", "user", "assistant":
			// The client's own system messages come after the agent's prompt
			// and the platform's rules.
			messages = append(messages, Message{Role: m.Role, Content: m.Content})
		}
	}
	as := As{Note: note, StartedBy: "person"}
	tools, err := s.Gateway.Tools(ctx, as, a.ID())
	if err != nil {
		return 0, err
	}
	llm, model, _ := s.route(ctx, a.ID(), a.Model)
	max := s.MaxRounds
	if max <= 0 {
		max = 25
	}
	calls := 0
	for round := 0; ; round++ {
		offer := tools
		if round == max {
			offer = nil // the last round must answer
			messages = append(messages, Message{Role: "system", Content: "You have used all your tool calls for this turn. Answer now with what you found."})
		}
		msg, err := llm.Chat(ctx, model, messages, offer, a.Sampling.Fields())
		if err != nil {
			return calls, err
		}
		if len(msg.ToolCalls) == 0 || offer == nil {
			out.content(msg.Text())
			return calls, nil
		}
		messages = append(messages, Message{Role: "assistant", Content: msg.Text(), ToolCalls: msg.ToolCalls})
		for _, c := range msg.ToolCalls {
			calls++
			out.reasoning(fmt.Sprintf("%s(%s)\n", c.Function.Name, shorten(c.Function.Arguments, 200)))
			text, isErr, err := s.Gateway.Call(ctx, as, a.ID(), c.Function.Name, c.Function.Arguments)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					return calls, err
				}
				text, isErr = "error: "+err.Error(), true
			}
			if isErr {
				out.reasoning("  → " + shorten(text, 300) + "\n")
			}
			messages = append(messages, Message{Role: "tool", ToolCallID: c.ID, Content: text})
		}
	}
}

func shorten(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return textcut.To(s, n) + "…"
	}
	return s
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "garrison"}})
}
