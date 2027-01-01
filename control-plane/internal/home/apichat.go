package home

// The app's chats: a person talks to one agent, privately (events.Chat).
// The API keeps the chats and their messages; a message goes on to the
// agent service with the person's own Keycloak access token, which the
// sign-in hands only to the API (AccessTokenHeader), and the agent's
// answer streams back as it comes. The turn runs in the agent service and
// goes on if the page closes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
)

// AccessTokenHeader carries the person's Keycloak access token, which the
// sign-in (oauth2-proxy) gives to the API's requests alone: Traefik's
// middleware for api.garrison.<domain> copies it from the sign-in's answer, and
// replaces any a browser sent.
const AccessTokenHeader = "X-Auth-Request-Access-Token"

// ChatAgents are the agent service's agents for the app, and its chat
// turns.
type ChatAgents interface {
	// Agents are those the token's person may talk to in unit, or the
	// Garrison-wide ones when unit is empty.
	Agents(ctx context.Context, token, unit string) ([]ChatAgent, error)
	// Turn sends a request for a chat's turn to the agent service and
	// returns its answer, a stream: POST .../messages with body, or GET
	// .../turn when body is nil.
	Turn(ctx context.Context, token string, chat int64, body []byte) (*http.Response, error)
}

// ChatAgent is an agent the app offers a chat with.
type ChatAgent struct {
	ID          string `json:"id"` // <unit>/<agent>
	Name        string `json:"name"`
	Description string `json:"description"`
	Wide        bool   `json:"wide"` // for all of Garrison: beside every page
}

// RemoteChatAgents is the agent service at base.
func RemoteChatAgents(base string) ChatAgents {
	return remoteChatAgents{base: strings.TrimSuffix(base, "/"), list: &http.Client{Timeout: 20 * time.Second}}
}

type remoteChatAgents struct {
	base string
	list *http.Client
}

func (a remoteChatAgents) Agents(ctx context.Context, token, unit string) ([]ChatAgent, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/app/agents?unit="+url.QueryEscape(unit), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := a.list.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("the agent service answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out []ChatAgent
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (a remoteChatAgents) Turn(ctx context.Context, token string, chat int64, body []byte) (*http.Response, error) {
	method, path, rd := http.MethodGet, "/turn", io.Reader(nil)
	if body != nil {
		method, path, rd = http.MethodPost, "/messages", strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+"/app/chats/"+strconv.FormatInt(chat, 10)+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req) // no timeout: a turn takes minutes
}

// errNoToken: the request came without the person's access token.
var errNoToken = errors.New("the sign-in gave no access token for the agents; sign in again")

func chatToken(r *http.Request) (string, error) {
	t := strings.TrimSpace(r.Header.Get(AccessTokenHeader))
	if t == "" {
		return "", errNoToken
	}
	return t, nil
}

// apiChatAgents: GET /v1/chats/agents?unit=U: the agents the person may
// talk to in U; without unit, the Garrison-wide ones (the commander).
func (s *Server) apiChatAgents(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	token, err := chatToken(r)
	if err != nil {
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	}
	unit := r.URL.Query().Get("unit")
	if unit != "" && !v.All && !v.Members[unit] {
		apiError(w, http.StatusNotFound, "no unit "+unit+" of yours")
		return
	}
	list, err := s.ChatAgents.Agents(r.Context(), token, unit)
	if err != nil {
		apiError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, list)
}

// apiChats: GET /v1/chats?agent=A: the person's chats, the latest first,
// with A or with every agent.
func (s *Server) apiChats(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	list, err := s.Chats.PersonChats(r.Context(), v.Person, r.URL.Query().Get("agent"))
	if err != nil {
		apiError(w, http.StatusBadGateway, "cannot read the chats")
		return
	}
	if list == nil {
		list = []events.Chat{}
	}
	writeJSON(w, list)
}

// apiNewChat: POST /v1/chats {"agent": "<unit>/<agent>"}: a new chat of the
// person with an agent they may talk to.
func (s *Server) apiNewChat(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	var in struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || !strings.Contains(in.Agent, "/") {
		apiError(w, http.StatusBadRequest, "agent: name it as <unit>/<agent>")
		return
	}
	token, err := chatToken(r)
	if err != nil {
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	}
	unit, _, _ := strings.Cut(in.Agent, "/")
	// The agents the person may talk to there: a unit's, or the wide ones.
	var offered []ChatAgent
	for _, where := range []string{unit, ""} {
		list, err := s.ChatAgents.Agents(r.Context(), token, where)
		if err != nil {
			apiError(w, http.StatusBadGateway, err.Error())
			return
		}
		offered = append(offered, list...)
	}
	found := false
	for _, a := range offered {
		found = found || a.ID == in.Agent
	}
	if !found {
		apiError(w, http.StatusNotFound, "no agent "+in.Agent+" for you to talk to")
		return
	}
	id, err := s.Chats.MakeChat(r.Context(), events.Chat{Person: v.Person, Agent: in.Agent})
	if err != nil {
		apiError(w, http.StatusBadGateway, "cannot start the chat")
		return
	}
	c, _, _ := s.Chats.ChatOf(r.Context(), id, v.Person)
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, c)
}

// chatOf is the chat the path names, if it is the person's.
func (s *Server) chatOf(w http.ResponseWriter, r *http.Request, v events.Visibility) (events.Chat, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusNotFound, "no such chat")
		return events.Chat{}, false
	}
	c, found, err := s.Chats.ChatOf(r.Context(), id, v.Person)
	if err != nil {
		log.Printf("api: %s: chat %d: %v", v.Person, id, err)
		apiError(w, http.StatusBadGateway, "cannot read the chat")
		return events.Chat{}, false
	}
	if !found {
		apiError(w, http.StatusNotFound, "no such chat")
		return events.Chat{}, false
	}
	return c, true
}

// apiChat: GET /v1/chats/{id}: a chat and its messages. It counts as read
// then, unless ?peek=1: a page nobody looks at keeps itself up to date.
func (s *Server) apiChat(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	c, ok := s.chatOf(w, r, v)
	if !ok {
		return
	}
	msgs, err := s.Chats.ChatMessages(r.Context(), c.ID)
	if err != nil {
		log.Printf("api: %s: chat %d: messages: %v", v.Person, c.ID, err)
		apiError(w, http.StatusBadGateway, "cannot read the chat")
		return
	}
	if msgs == nil {
		msgs = []events.ChatMessage{}
	}
	// Opened: what the agent wrote is read now.
	if c.Unread && r.URL.Query().Get("peek") == "" {
		if err := s.Chats.ReadChat(r.Context(), c.ID); err == nil {
			c.Unread = false
		}
	}
	writeJSON(w, map[string]any{"chat": c, "messages": msgs})
}

// apiChatPicture: GET /v1/chats/{id}/pictures/{picture}: a picture the
// person sent there.
func (s *Server) apiChatPicture(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	c, ok := s.chatOf(w, r, v)
	if !ok {
		return
	}
	pic, found, err := s.Chats.ChatPicture(r.Context(), r.PathValue("picture"), v.Person)
	if err != nil {
		apiError(w, http.StatusBadGateway, "cannot read the picture")
		return
	}
	if !found || pic.Chat != c.ID {
		apiError(w, http.StatusNotFound, "no such picture")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(pic.JPEG)
}

// apiChatSay: POST /v1/chats/{id}/messages {"text": ...}: the person says
// text; the agent's answer streams back. apiChatTurn: GET
// /v1/chats/{id}/turn: the turn running now, from its start; 204 if none.
func (s *Server) apiChatSay(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	s.chatTurn(w, r, v, true)
}

func (s *Server) apiChatTurn(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	s.chatTurn(w, r, v, false)
}

func (s *Server) chatTurn(w http.ResponseWriter, r *http.Request, v events.Visibility, say bool) {
	c, ok := s.chatOf(w, r, v)
	if !ok {
		return
	}
	token, err := chatToken(r)
	if err != nil {
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	}
	var body []byte
	if say {
		var in struct {
			Text     string   `json:"text"`
			Pictures []string `json:"pictures,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" && len(in.Pictures) == 0 {
			apiError(w, http.StatusBadRequest, "say something: text is empty")
			return
		}
		body, _ = json.Marshal(in)
	}
	resp, err := s.ChatAgents.Turn(r.Context(), token, c.ID, body)
	if err != nil {
		apiError(w, http.StatusBadGateway, "the agents cannot be reached")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNoContent {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&e)
		if e.Error.Message == "" {
			e.Error.Message = fmt.Sprintf("the agents answered %d", resp.StatusCode)
		}
		apiError(w, resp.StatusCode, e.Error.Message)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
