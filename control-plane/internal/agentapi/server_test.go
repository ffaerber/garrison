package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
)

type fakeAgents []agents.Agent

func (f fakeAgents) All(context.Context) ([]agents.Agent, error) { return f, nil }
func (f fakeAgents) Get(_ context.Context, id string) (agents.Agent, bool, error) {
	for _, a := range f {
		if a.ID() == id {
			return a, true, nil
		}
	}
	return agents.Agent{}, false, nil
}

// unitReads counts fakeAgents' reads of a unit's agents (InUnit).
var unitReads atomic.Int64

func (f fakeAgents) InUnit(_ context.Context, unit string) ([]agents.Agent, error) {
	unitReads.Add(1)
	var out []agents.Agent
	for _, a := range f {
		if a.Unit == unit {
			out = append(out, a)
		}
	}
	return out, nil
}

type fakeVerifier map[string]gateway.Person

func (f fakeVerifier) Verify(_ context.Context, tok string) (gateway.Person, error) {
	if p, ok := f[tok]; ok {
		return p, nil
	}
	return gateway.Person{}, errors.New("bad token")
}

// fakeLLM answers each request with the next of answers, and records them.
type fakeLLM struct {
	mu       sync.Mutex
	answers  []Message
	requests []map[string]any
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer llm-key" {
		http.Error(w, "no key", 401)
		return
	}
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.requests = append(f.requests, body)
	if body["stream"] == true { // a forwarded task
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"A title\"}}]}\n\ndata: [DONE]\n\n")
		return
	}
	a := Message{Role: "assistant", Content: "no more answers"}
	if len(f.answers) > 0 {
		a, f.answers = f.answers[0], f.answers[1:]
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": a}}})
}

// fakeMCP is the gateway: it records who called which tool for which agent.
type fakeMCP struct {
	mu     sync.Mutex
	calls  []string // "token agent tool"
	seen   []string // "owner|started by" of each request
	merges []string // the merge mode a request named, if it named one
}

func (f *fakeMCP) mergeModes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.merges)
}

func (f *fakeMCP) headers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// sawUnattended tells whether a request came without a token, for owner,
// started by startedBy, with the service key.
func (f *fakeMCP) sawUnattended(owner, startedBy string) bool {
	for _, h := range f.headers() {
		if h == "|"+owner+"|"+startedBy+"|k" {
			return true
		}
	}
	return false
}

func (f *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// A run is for the person its note names; a token never comes along.
	note := r.Header.Get(gateway.NoteHeader)
	if p, err := gateway.ReadNote(testNoteKey, note); err == nil {
		note = "note-" + p.Name
	}
	if a := r.Header.Get("Authorization"); a != "" {
		note = "a token came along: " + a
	}
	f.seen = append(f.seen, note+"|"+r.Header.Get(gateway.OwnerHeader)+"|"+r.Header.Get(gateway.StartedByHeader)+"|"+r.Header.Get(gateway.ServiceHeader))
	if v := r.Header.Get(gateway.MergeHeader); v != "" {
		f.merges = append(f.merges, v)
	}
	var req struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	who := note + " " + r.Header.Get(AgentHeader)
	switch req.Method {
	case "tools/list":
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"read_file","description":"Reads a file.","inputSchema":{"type":"object"}}]}}`)
	case "tools/call":
		f.calls = append(f.calls, who+" "+req.Params.Name)
		if req.Params.Name != "read_file" {
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"unknown tool `+req.Params.Name+`"}}`)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"services: {}"}]}}`)
	}
}

func toolCall(id, name, args string) ToolCall {
	var c ToolCall
	c.ID, c.Type = id, "function"
	c.Function.Name, c.Function.Arguments = name, args
	return c
}

// testNoteKey signs the tests' notes.
const testNoteKey = "notes"

func setup(t *testing.T, answers ...Message) (*Server, *fakeLLM, *fakeMCP) {
	t.Helper()
	llm := &fakeLLM{answers: answers}
	ls := httptest.NewServer(llm)
	t.Cleanup(ls.Close)
	mcp := &fakeMCP{}
	ms := httptest.NewServer(mcp)
	t.Cleanup(ms.Close)
	s := &Server{
		Agents: fakeAgents{
			{Unit: "homepage", Name: "reader", Description: "Reads", Tools: []string{"read_file"}, Prompt: "You read files."},
			{Unit: "garrison", Name: "operator", Model: "big-model", Prompt: "You operate."},
		},
		Verifier:     fakeVerifier{"tok-alice": {Name: "alice"}},
		NoteKey:      testNoteKey,
		LLM:          &LLM{URL: ls.URL, Key: "llm-key"},
		Gateway:      &Gateway{URL: ms.URL},
		Domain:       "example.com",
		DefaultModel: "small-model",
	}
	return s, llm, mcp
}

// appChats are the tests' chats in the app, by server, chat, agent and
// person: a test names a chat, and says in it again to go on. The key
// holds the server itself, not its address as text: a
// server no test held any more was collected, the next test's server got
// its address, and found the old one's chat, which its own store did not
// have ("no such chat", now and then).
var appChats sync.Map

type appChatKey struct {
	s                   *Server
	chat, agent, person string
}

// sayIn says text, as the person of token, in the test's chat named chat with
// agent (unit/name), as the app does, and waits for the turn's end: the
// status of starting it, its steps and its answer (the error, if it did
// not start).
func sayIn(t *testing.T, s *Server, token, chat, agent, text string) (status int, steps, answer string) {
	t.Helper()
	ctx := context.Background()
	if s.Chats == nil {
		s.Chats = &events.MemoryChats{}
	}
	person, err := s.Verifier.Verify(ctx, token)
	if err != nil {
		return http.StatusUnauthorized, "", err.Error()
	}
	key := appChatKey{s, chat, agent, person.Name}
	v, ok := appChats.Load(key)
	if !ok {
		id, err := s.Chats.MakeChat(ctx, events.Chat{Person: person.Name, Agent: agent})
		if err != nil {
			t.Fatal(err)
		}
		appChats.Store(key, id)
		v = id
	}
	turn, status, err := s.startAppTurn(ctx, token, person, v.(int64), text, nil)
	if err != nil {
		return status, "", err.Error()
	}
	_, _, ch, stop := turn.listen()
	defer stop()
	for range ch {
	}
	turn.mu.Lock()
	final := turn.final
	turn.mu.Unlock()
	if final.Kind != "done" {
		e, _ := final.Data["error"].(string)
		return http.StatusOK, "", e
	}
	steps, _ = final.Data["steps"].(string)
	answer, _ = final.Data["text"].(string)
	return http.StatusOK, steps, answer
}

func TestAChatNeedsAToken(t *testing.T) {
	s, llm, _ := setup(t)
	s.Chats = &events.MemoryChats{}
	for _, tok := range []string{"", "forged"} {
		r := httptest.NewRequest(http.MethodPost, "/app/chats/1/messages", strings.NewReader(`{"text":"hi"}`))
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("token %q: %d", tok, w.Code)
		}
	}
	if len(llm.requests) != 0 {
		t.Error("the LLM was asked without a person")
	}
}
func TestATurnUsesTheAgentsToolsAsThePerson(t *testing.T) {
	s, llm, mcp := setup(t,
		Message{Role: "assistant", ToolCalls: []ToolCall{toolCall("c1", "read_file", `{"repo":"todo","path":"compose.yaml"}`), toolCall("c2", "propose_change", `{}`)}},
		Message{Role: "assistant", Content: "It has no services."},
	)
	status, reasoning, content := sayIn(t, s, "tok-alice", "chat-1", "homepage/reader", "What is in todo's compose.yaml?")
	if status != 200 || content != "It has no services." {
		t.Fatalf("answer: %d %q", status, content)
	}
	if !strings.Contains(reasoning, "read_file(") || !strings.Contains(reasoning, "unknown tool propose_change") {
		t.Errorf("reasoning = %q", reasoning)
	}
	// The tools went to the gateway with alice's token, for this agent; the
	// one it lacks was refused there.
	if strings.Join(mcp.calls, ",") != "tok-alice homepage/reader read_file,tok-alice homepage/reader propose_change" {
		t.Errorf("tool calls = %v", mcp.calls)
	}
	first := llm.requests[0]
	msgs := first["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	if first["model"] != "small-model" || !strings.Contains(sys, `You are reader, an agent of Garrison at example.com, here working in the unit "homepage"`) || !strings.Contains(sys, "Rules of the platform") {
		t.Errorf("first request: model %v, system %q", first["model"], sys)
	}
	if last := msgs[len(msgs)-1].(map[string]any); last["role"] != "user" || last["content"] != "What is in todo's compose.yaml?" {
		t.Errorf("messages = %v", msgs)
	}
	if tools := first["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools = %v", tools)
	}
	// The tool results went back to the LLM.
	second := llm.requests[1]["messages"].([]any)
	if last := second[len(second)-1].(map[string]any); last["role"] != "tool" || !strings.Contains(last["content"].(string), "unknown tool") {
		t.Errorf("last message of the second request = %v", last)
	}
	if !strings.Contains(second[len(second)-2].(map[string]any)["content"].(string), "services: {}") {
		t.Errorf("read_file's result missing: %v", second)
	}
}
func TestAnAgentsOwnModel(t *testing.T) {
	s, llm, _ := setup(t, Message{Role: "assistant", Content: "Fine."})
	if status, _, answer := sayIn(t, s, "tok-alice", "chat-1", "garrison/operator", "Hi"); status != 200 || answer != "Fine." {
		t.Errorf("answer: %d %q", status, answer)
	}
	if llm.requests[0]["model"] != "big-model" {
		t.Errorf("model = %v", llm.requests[0]["model"])
	}
}
func TestUnknownAgent(t *testing.T) {
	s, llm, _ := setup(t)
	if status, _, _ := sayIn(t, s, "tok-alice", "chat-1", "homepage/nobody", "Hi"); status != http.StatusNotFound {
		t.Errorf("unknown agent: %d", status)
	}
	if len(llm.requests) != 0 {
		t.Error("the LLM was asked")
	}
}
func TestATurnEnds(t *testing.T) {
	loop := Message{Role: "assistant", ToolCalls: []ToolCall{toolCall("c", "read_file", `{}`)}}
	s, llm, _ := setup(t, loop, loop, loop, Message{Role: "assistant", Content: "Done looking."})
	s.MaxRounds = 2
	_, steps, answer := sayIn(t, s, "tok-alice", "chat-1", "homepage/reader", "Look forever")
	if !strings.Contains(answer, "Done looking.") && !strings.Contains(steps, "read_file") {
		t.Errorf("answer: %q", answer)
	}
	if len(llm.requests) != 3 || llm.requests[2]["tools"] != nil {
		t.Fatalf("%d requests, want 3, the last without tools: %v", len(llm.requests), llm.requests)
	}
}

// The dashboard asks which agents work now, with the service key; nobody
// else learns who works for whom.
func TestRunningNeedsTheServiceKey(t *testing.T) {
	s, _, _ := setup(t)
	s.Gateway = &Gateway{ServiceKey: "k"}
	for _, key := range []string{"", "wrong"} {
		r := httptest.NewRequest(http.MethodGet, "/internal/running", nil)
		r.Header.Set(gateway.ServiceHeader, key)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("key %q: %d", key, w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/internal/running", nil)
	r.Header.Set(gateway.ServiceHeader, "k")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("without sandboxes: %d %s", w.Code, w.Body)
	}
}
