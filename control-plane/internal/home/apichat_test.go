package home

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
)

// fakeChatAgents is the agent service: coder in todo for everyone, the
// commander for all of Garrison; a turn answers what it was told.
type fakeChatAgents struct {
	tokens []string // the token of each call
	said   []string // what each turn was given
}

func (f *fakeChatAgents) Agents(_ context.Context, token, unit string) ([]ChatAgent, error) {
	f.tokens = append(f.tokens, token)
	switch unit {
	case "":
		return []ChatAgent{{ID: "garrison/commander", Name: "commander", Wide: true}}, nil
	case "todo":
		return []ChatAgent{{ID: "todo/coder", Name: "coder"}}, nil
	}
	return nil, nil
}

func (f *fakeChatAgents) Turn(_ context.Context, token string, chat int64, body []byte) (*http.Response, error) {
	f.tokens = append(f.tokens, token)
	if body == nil {
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	f.said = append(f.said, string(body))
	if strings.Contains(string(body), "busy") {
		return &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"the agent is still answering here"}}`))}, nil
	}
	if strings.Contains(string(body), "down") {
		return nil, errors.New("connection refused")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("event: text\ndata: {\"text\":\"Blue it is.\"}\n\nevent: done\ndata: {}\n\n"))}, nil
}

// chatSend is apiSend with the sign-in's access token.
func chatSend(h http.Handler, method, who, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(UserHeader, who)
	r.Header.Set(AccessTokenHeader, "tok-"+who)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://app.garrison.home.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestChatsArePrivate(t *testing.T) {
	s, _ := server()
	s.Access = access{"alice": {All: true}, "bob": {Members: map[string]bool{"todo": true}}, "dave": {}}
	chats, agents := &events.MemoryChats{}, &fakeChatAgents{}
	s.Chats, s.ChatAgents = chats, agents
	h := s.APIHandler("https://app.garrison.home.test")

	// The agents of a unit, for its people; the wide ones for everyone.
	if w := chatSend(h, "GET", "bob", "/v1/chats/agents?unit=todo", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"todo/coder"`) {
		t.Errorf("bob's agents in todo: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "GET", "dave", "/v1/chats/agents?unit=todo", ""); w.Code != 404 {
		t.Errorf("dave, not in todo: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "GET", "dave", "/v1/chats/agents", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "garrison/commander") {
		t.Errorf("dave's commander: %d %s", w.Code, w.Body)
	}
	// Without the sign-in's token, no agent.
	if w := apiSend(h, "GET", "bob", "/v1/chats/agents", ""); w.Code != 401 {
		t.Errorf("without a token: %d", w.Code)
	}

	// bob starts a chat with todo's coder; not with an agent he may not use.
	if w := chatSend(h, "POST", "bob", "/v1/chats", `{"agent":"lab/coder"}`); w.Code != 404 {
		t.Errorf("an agent not offered: %d %s", w.Code, w.Body)
	}
	w := chatSend(h, "POST", "bob", "/v1/chats", `{"agent":"todo/coder"}`)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"id":1`) {
		t.Fatalf("new chat: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "POST", "bob", "/v1/chats", `{"agent":"garrison/commander"}`); w.Code != 201 {
		t.Errorf("the commander: %d %s", w.Code, w.Body)
	}

	// He talks; the answer streams back, the turn given his token.
	w = chatSend(h, "POST", "bob", "/v1/chats/1/messages", `{"text":"Make the background blue."}`)
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(w.Body.String(), "Blue it is.") {
		t.Fatalf("say: %d %s", w.Code, w.Body)
	}
	if last := agents.tokens[len(agents.tokens)-1]; last != "tok-bob" || agents.said[0] != `{"text":"Make the background blue."}` {
		t.Errorf("turn: %v %v", agents.tokens, agents.said)
	}
	if w := chatSend(h, "POST", "bob", "/v1/chats/1/messages", `{"text":"busy?"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "still answering") {
		t.Errorf("busy: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "POST", "bob", "/v1/chats/1/messages", `{"text":"down?"}`); w.Code != 502 {
		t.Errorf("agents down: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "GET", "bob", "/v1/chats/1/turn", ""); w.Code != 204 {
		t.Errorf("no turn running: %d", w.Code)
	}

	// Only bob's: alice, a root admin, does not see it, nor talk in it.
	if w := chatSend(h, "GET", "bob", "/v1/chats", ""); w.Code != 200 || strings.Count(w.Body.String(), `"person":"bob"`) != 2 {
		t.Errorf("bob's chats: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "GET", "bob", "/v1/chats?agent=todo/coder", ""); strings.Count(w.Body.String(), `"id"`) != 1 {
		t.Errorf("bob's with coder: %s", w.Body)
	}
	if w := chatSend(h, "GET", "alice", "/v1/chats", ""); w.Body.String() != "[]\n" {
		t.Errorf("alice's chats: %s", w.Body)
	}
	for _, p := range []string{"/v1/chats/1", "/v1/chats/1/turn"} {
		if w := chatSend(h, "GET", "alice", p, ""); w.Code != 404 {
			t.Errorf("alice, %s: %d", p, w.Code)
		}
	}
	if w := chatSend(h, "POST", "alice", "/v1/chats/1/messages", `{"text":"hi"}`); w.Code != 404 {
		t.Errorf("alice talks in bob's: %d", w.Code)
	}
	if w := chatSend(h, "GET", "bob", "/v1/chats/1", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"agent":"todo/coder"`) || !strings.Contains(w.Body.String(), `"messages":[]`) {
		t.Errorf("bob's chat: %d %s", w.Code, w.Body)
	}
}

// What an agent writes in a chat is unread until the person opens it.
func TestAChatIsUnreadUntilOpened(t *testing.T) {
	s, _ := server()
	s.Access = access{"bob": {Members: map[string]bool{"todo": true}}}
	chats := &events.MemoryChats{}
	s.Chats, s.ChatAgents = chats, &fakeChatAgents{}
	h := s.APIHandler("https://app.garrison.home.test")
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "bob", Agent: "todo/asker"})
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: "Blue or green?"})
	if w := chatSend(h, "GET", "bob", "/v1/chats", ""); !strings.Contains(w.Body.String(), `"unread":true`) {
		t.Fatalf("bob's chats: %s", w.Body)
	}
	if w := chatSend(h, "GET", "bob", "/v1/chats/1", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Blue or green?") {
		t.Fatalf("opened: %d %s", w.Code, w.Body)
	}
	if w := chatSend(h, "GET", "bob", "/v1/chats", ""); !strings.Contains(w.Body.String(), `"unread":false`) {
		t.Errorf("still unread once opened: %s", w.Body)
	}
	// The person's own message leaves it read.
	chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatPerson, Text: "Green."})
	if c, _, _ := chats.ChatByID(ctx, id); c.Unread {
		t.Error("unread after the person's own message")
	}
}
