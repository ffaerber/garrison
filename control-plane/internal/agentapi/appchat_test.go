package agentapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
)

// say posts text to chat id as the holder of token; the answer's events.
func say(t *testing.T, s *Server, token, id, text string) (int, []string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"text": text})
	r := httptest.NewRequest(http.MethodPost, "/app/chats/"+id+"/messages", strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w.Code, sse(w.Body.String())
}

// sse is a stream's events, as "kind data".
func sse(body string) []string {
	var out []string
	kind := ""
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		if k, ok := strings.CutPrefix(line, "event: "); ok {
			kind = k
		} else if d, ok := strings.CutPrefix(line, "data: "); ok {
			out = append(out, kind+" "+d)
		}
	}
	return out
}

func TestAnAppChatIsTheAgentsTurnAsThePerson(t *testing.T) {
	s, llm, mcp := setup(t,
		Message{Role: "assistant", ToolCalls: []ToolCall{toolCall("c1", "read_file", `{"repo":"todo","path":"page.html"}`)}},
		Message{Role: "assistant", Content: "It is white."},
		Message{Role: "assistant", Content: "Blue, then."},
	)
	s.Verifier = fakeVerifier{"tok-alice": {Name: "alice"}, "tok-bob": {Name: "bob"}}
	chats := &events.MemoryChats{}
	s.Chats = chats
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/reader"})

	// Only alice's: bob, and a chat that does not exist, get nothing.
	if code, _ := say(t, s, "tok-bob", "1", "hi"); code != http.StatusNotFound {
		t.Errorf("bob in alice's chat: %d", code)
	}
	if code, _ := say(t, s, "forged", "1", "hi"); code != http.StatusUnauthorized {
		t.Errorf("a forged token: %d", code)
	}
	if code, _ := say(t, s, "tok-alice", "1", " "); code != http.StatusBadRequest {
		t.Errorf("nothing said: %d", code)
	}

	code, got := say(t, s, "tok-alice", "1", "What colour is the page?\nThe todo app's.")
	if code != 200 || len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "done ") || !strings.Contains(got[len(got)-1], `"text":"It is white."`) {
		t.Fatalf("answer: %d %v", code, got)
	}
	if !strings.Contains(strings.Join(got, "\n"), "step ") || !strings.Contains(got[len(got)-1], "read_file(") {
		t.Errorf("the steps are not told: %v", got)
	}
	if strings.Join(mcp.calls, ",") != "note-alice homepage/reader read_file" {
		t.Errorf("tools ran as %v", mcp.calls)
	}
	msgs, _ := chats.ChatMessages(ctx, id)
	if len(msgs) != 2 || msgs[0].Role != events.ChatPerson || msgs[1].Text != "It is white." || !strings.Contains(msgs[1].Steps, "read_file(") {
		t.Fatalf("stored: %+v", msgs)
	}
	c, _, _ := chats.ChatOf(ctx, id, "alice")
	if c.Title != "What colour is the page?" || c.Working {
		t.Errorf("chat: %+v", c)
	}

	// The next message carries what was said before.
	if code, got := say(t, s, "tok-alice", "1", "Make it blue."); code != 200 || !strings.Contains(got[len(got)-1], "Blue, then.") {
		t.Fatalf("second: %d %v", code, got)
	}
	last := llm.requests[len(llm.requests)-1]["messages"].([]any)
	var said []string
	for _, m := range last[1:] {
		said = append(said, m.(map[string]any)["role"].(string)+": "+m.(map[string]any)["content"].(string))
	}
	if strings.Join(said, " | ") != "user: What colour is the page?\nThe todo app's. | assistant: It is white. | user: Make it blue." {
		t.Errorf("the turn saw %q", said)
	}
}

func TestOneTurnAtATimeInAnAppChat(t *testing.T) {
	s, _, _ := setup(t)
	chats := &events.MemoryChats{}
	s.Chats = chats
	id, _ := chats.MakeChat(context.Background(), events.Chat{Person: "alice", Agent: "homepage/reader"})
	busy := &appTurn{}
	s.appRuns.runs = map[int64]*appTurn{id: busy}
	if code, _ := say(t, s, "tok-alice", "1", "hi"); code != http.StatusConflict {
		t.Errorf("while answering: %d", code)
	}
	// Following it: what was said so far, then what follows.
	busy.send(appEvent{"text", map[string]any{"text": "Half"}})
	done := make(chan []string)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/app/chats/1/turn", nil)
		r.Header.Set("Authorization", "Bearer tok-alice")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		done <- sse(w.Body.String())
	}()
	time.Sleep(50 * time.Millisecond)
	busy.send(appEvent{"done", map[string]any{"text": "Half done."}})
	select {
	case got := <-done:
		if len(got) < 2 || got[0] != `text {"text":"Half"}` || !strings.HasPrefix(got[len(got)-1], "done ") {
			t.Errorf("followed: %v", got)
		}
		// Its end once (review finding 18).
		n := 0
		for _, e := range got {
			if strings.HasPrefix(e, "done ") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("done %d times: %v", n, got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("following never ended")
	}
	delete(s.appRuns.runs, id)
	// Marked working, though no turn runs (clearing it had failed): asked
	// for its turn, it is cleared, so the page stops asking (finding 16).
	chats.SetChatWorking(context.Background(), id, true)
	r := httptest.NewRequest(http.MethodGet, "/app/chats/1/turn", nil)
	r.Header.Set("Authorization", "Bearer tok-alice")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if c, _, _ := chats.ChatOf(context.Background(), id, "alice"); w.Code != http.StatusNoContent || c.Working {
		t.Errorf("a stale working chat: %d, working %v", w.Code, c.Working)
	}
}

func TestTheAgentsOfAUnitAndTheWideOnes(t *testing.T) {
	s, _, _ := setup(t)
	s.Agents = fakeAgents{
		{Unit: "garrison", Name: "coder", Description: "Changes code"},
		{Unit: "garrison", Name: "commander", Description: "Finds the agent", Wide: true},
		{Unit: "garrison", Name: "operator", Description: "Sets up units", Wide: true},
		{Unit: "todo", Name: "coder", Description: "Changes code"},
	}
	list := func(q string) string {
		r := httptest.NewRequest(http.MethodGet, "/app/agents"+q, nil)
		r.Header.Set("Authorization", "Bearer tok-alice")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		var got []appAgent
		json.Unmarshal(w.Body.Bytes(), &got)
		var ids []string
		for _, a := range got {
			ids = append(ids, a.ID)
		}
		return strings.Join(ids, ",")
	}
	before := unitReads.Load()
	if got := list("?unit=todo"); got != "todo/coder" {
		t.Errorf("in todo: %s", got)
	}
	// The unit's agents are read once, not once per agent.
	if n := unitReads.Load() - before; n != 1 {
		t.Errorf("the unit's agents were read %d times", n)
	}
	if got := list(""); got != "garrison/commander,garrison/operator" {
		t.Errorf("for all of Garrison: %s", got)
	}
}

// From a chat in the app, a hand-over starts the person's own chat with
// the agent there, which answers in it.
func TestHandingOverFromAnAppChat(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	chats := &events.MemoryChats{}
	s.Chats = chats
	ctx := context.Background()
	chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	code, got := say(t, s, "tok-alice", "1", `call ask_agent {"agent":"homepage/tester","task":"A website for our candy.","done_when":"y","mode":"hand_over"}`)
	if code != 200 || !strings.Contains(strings.Join(got, "\n"), "https://app.garrison.example.com/u/homepage/tester?chat=2") {
		t.Fatalf("lead: %d %v", code, got)
	}
	deadline := time.Now().Add(10 * time.Second)
	var msgs []events.ChatMessage
	for time.Now().Before(deadline) {
		if msgs, _ = chats.ChatMessages(ctx, 2); len(msgs) == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	c, found, _ := chats.ChatOf(ctx, 2, "alice")
	if !found || c.Agent != "homepage/tester" || len(msgs) != 2 || msgs[0].Text != "Handed over by homepage/lead: A website for our candy." ||
		!strings.Contains(msgs[1].Text, "homepage/lead asks you, working for alice") || !strings.Contains(msgs[1].Text, "Task: A website for our candy.") {
		t.Errorf("alice's chat with the tester: %+v %+v", c, msgs)
	}
}

// A chain handed to its lead from a chat in the app: the lead's first turn
// in the person's new chat is held to the chain's merge, as it would be
// outside the app (review finding 04).
func TestAChainHandedOverInTheAppKeepsItsMerge(t *testing.T) {
	s, _, mcp := setup(t)
	s.Agents = fakeAgents{
		{Unit: "homepage", Name: "lead", Prompt: "Lead.", Asks: []string{"homepage/tester"}},
		{Unit: "homepage", Name: "tester", Prompt: "Test.", Tools: []string{"list_repos"},
			Chains: []agents.Chain{{Name: "pages", Lead: "tester", Merge: agents.MergeAuto}}},
	}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	chats := &events.MemoryChats{}
	s.Chats = chats
	ctx := context.Background()
	chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	code, got := say(t, s, "tok-alice", "1", `call ask_agent {"agent":"homepage/tester","task":"Run the chain pages: \u0063all list_repos {}","done_when":"y","mode":"hand_over"}`)
	if code != 200 || !strings.Contains(strings.Join(got, "\n"), "?chat=2") {
		t.Fatalf("lead: %d %v", code, got)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(mcp.mergeModes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if modes := mcp.mergeModes(); len(modes) == 0 || modes[0] != agents.MergeAuto {
		t.Errorf("merge modes the gateway heard: %v, want %s", modes, agents.MergeAuto)
	}
}
