package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// The app's chats: a person talks to one agent, privately (events.Chat).
// The API at api.garrison.<domain> keeps the chats and passes each message here,
// with the person's own access token, checked here and not kept (appPerson);
// a turn runs here, as the person,
// stores its answer and goes on when the person closes the page.

// AppChatPrefix starts the chat id of an app's chat, as the sandboxes
// and traces know it: app:<id>.
const AppChatPrefix = "app:"

// appChatStream: what a turn sends while it runs, as Server-Sent Events:
// step (a line of what it does), text (a piece of its answer), retract
// (the text so far was a step before a tool call: drop it, a step
// follows), and done with the stored answer and steps, or failed with why.

// appTurns are the turns running, by chat, so that a page opened again
// follows the one running.
type appTurns struct {
	mu   sync.Mutex
	runs map[int64]*appTurn
}

// appTurn is one running turn: what it said so far, and who listens.
type appTurn struct {
	mu        sync.Mutex
	steps     strings.Builder
	text      strings.Builder
	listeners map[int]chan appEvent
	next      int
	done      bool
	final     appEvent
}

type appEvent struct {
	Kind string         // step, text, done, failed
	Data map[string]any // its JSON
}

func (t *appTurn) send(e appEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch e.Kind {
	case "step":
		t.steps.WriteString(e.Data["text"].(string))
	case "text":
		t.text.WriteString(e.Data["text"].(string))
	case "retract": // the text so far was a step, now among the steps
		t.text.Reset()
	case "done", "failed":
		t.done, t.final = true, e
	}
	for _, ch := range t.listeners {
		select {
		case ch <- e:
		default: // a listener that cannot keep up misses pieces; done tells all
		}
	}
	if t.done {
		for id, ch := range t.listeners {
			close(ch)
			delete(t.listeners, id)
		}
	}
}

// listen returns what was said so far, and a channel of what follows; nil
// when the turn is over.
func (t *appTurn) listen() (string, string, chan appEvent, func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return t.steps.String(), t.text.String(), nil, func() {}
	}
	if t.listeners == nil {
		t.listeners = map[int]chan appEvent{}
	}
	id := t.next
	t.next++
	ch := make(chan appEvent, 256)
	t.listeners[id] = ch
	return t.steps.String(), t.text.String(), ch, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if c, ok := t.listeners[id]; ok {
			close(c)
			delete(t.listeners, id)
		}
	}
}

// appOut is a turn's output: steps and answer, sent to whoever listens.
type appOut struct {
	turn *appTurn
	mu   sync.Mutex
	text strings.Builder
}

func (o *appOut) reasoning(s string) {
	if s != "" {
		o.turn.send(appEvent{"step", map[string]any{"text": s}})
	}
}

func (o *appOut) content(s string) {
	o.mu.Lock()
	o.text.WriteString(s)
	o.mu.Unlock()
	o.turn.send(appEvent{"text", map[string]any{"text": s}})
}

// step: what it wrote was a step before a tool call, not the answer.
func (o *appOut) step() {
	o.mu.Lock()
	t := strings.TrimSpace(o.text.String())
	o.text.Reset()
	o.mu.Unlock()
	o.turn.send(appEvent{"retract", map[string]any{}})
	if t != "" {
		o.reasoning(t + "\n")
	}
}

func (o *appOut) answer() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.TrimSpace(o.text.String())
}

// appChatID is the chat of a request's path value id.
func appChatID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// appPerson is the person whose access token the request carries, and the
// note that they asked, which the run goes on with instead of the token.
func (s *Server) appPerson(w http.ResponseWriter, r *http.Request) (gateway.Person, string, bool) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		apiError(w, http.StatusUnauthorized, "a Keycloak access token is required")
		return gateway.Person{}, "", false
	}
	person, err := s.Verifier.Verify(r.Context(), raw)
	if err != nil {
		log.Printf("agents: app chat: refused token: %v", err)
		apiError(w, http.StatusUnauthorized, "invalid token")
		return gateway.Person{}, "", false
	}
	return person, gateway.WriteNote(s.NoteKey, person, time.Now().Add(gateway.NoteLasts)), true
}

// appSay: POST /app/chats/{id}/messages, {"text": ...}: the person says
// text in their chat, and the agent answers; the answer streams back
// (appChatStream) while the turn runs. The turn goes on if the caller
// goes away; its answer is stored either way.
func (s *Server) appSay(w http.ResponseWriter, r *http.Request) {
	person, note, ok := s.appPerson(w, r)
	if !ok {
		return
	}
	id, ok := appChatID(r)
	if !ok {
		apiError(w, http.StatusNotFound, "no such chat")
		return
	}
	var in struct {
		Text     string   `json:"text"`
		Pictures [][]byte `json:"pictures"` // base64 in JSON
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" && len(in.Pictures) == 0 {
		apiError(w, http.StatusBadRequest, "say something: text is empty")
		return
	}
	if len(in.Pictures) > MaxPictures {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("at most %d pictures in one message", MaxPictures))
		return
	}
	for i, raw := range in.Pictures {
		pic, err := asJPEG(raw)
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		in.Pictures[i] = pic
	}
	if x, ok := s.waitingQuestion(r.Context(), person.Name, id); ok {
		if len(in.Pictures) > 0 {
			apiError(w, http.StatusBadRequest, "a question waits here for an answer in words; answer it first, then send the picture")
			return
		}
		s.answerInApp(w, r, x, in.Text)
		return
	}
	turn, status, err := s.startAppTurn(r.Context(), note, person, id, in.Text, nil, in.Pictures...)
	if err != nil {
		apiError(w, status, err.Error())
		return
	}
	s.streamAppTurn(w, r, turn)
}

// waitingQuestion is the question an agent asked person in their chat id
// (ask_person, posted there by AppPoster) that waits for its answer.
func (s *Server) waitingQuestion(ctx context.Context, person string, id int64) (events.Question, bool) {
	if s.Questions == nil || s.Questions.Store == nil {
		return events.Question{}, false
	}
	list, err := s.Questions.Store.Questions(ctx, events.QuestionWaiting)
	if err != nil {
		return events.Question{}, false
	}
	for _, x := range list {
		if x.Channel == AppChannel(id) && x.Person == person {
			return x, true
		}
	}
	return events.Question{}, false
}

// answerInApp keeps the person's answer to x in its chat: no turn starts,
// the routine that asked goes on with it there (Questions.Check reads it).
func (s *Server) answerInApp(w http.ResponseWriter, r *http.Request, x events.Question, text string) {
	id, _ := appChannelID(x.Channel)
	if _, err := s.Chats.AddChatMessage(r.Context(), events.ChatMessage{Chat: id, Role: events.ChatPerson, Text: text}); err != nil {
		apiError(w, http.StatusBadGateway, "cannot store the message")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	b, _ := json.Marshal(map[string]string{"id": "", "steps": "",
		"text": fmt.Sprintf("Passed on: %s goes on with your answer, and says here what it did.", x.Agent)})
	fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
}

// appFollow: GET /app/chats/{id}/turn: the running turn of the chat,
// from its start, as appSay streams it; 204 when none runs.
func (s *Server) appFollow(w http.ResponseWriter, r *http.Request) {
	person, _, ok := s.appPerson(w, r)
	if !ok {
		return
	}
	id, ok := appChatID(r)
	if !ok {
		apiError(w, http.StatusNotFound, "no such chat")
		return
	}
	chat, found, err := s.Chats.ChatOf(r.Context(), id, person.Name)
	if err != nil || !found {
		apiError(w, http.StatusNotFound, "no such chat")
		return
	}
	s.appRuns.mu.Lock()
	turn := s.appRuns.runs[id]
	s.appRuns.mu.Unlock()
	if turn == nil {
		// None runs here: a chat still marked working was left so when
		// clearing it failed. Cleared now, or the page, told it works,
		// would ask for its turn again and again.
		if chat.Working {
			if err := s.Chats.SetChatWorking(r.Context(), id, false); err != nil {
				log.Printf("agents: chat %d: %v", id, err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.streamAppTurn(w, r, turn)
}

// streamAppTurn sends turn as Server-Sent Events until it ends or the
// caller goes.
func (s *Server) streamAppTurn(w http.ResponseWriter, r *http.Request, turn *appTurn) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	send := func(e appEvent) {
		b, _ := json.Marshal(e.Data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Kind, b)
		flush()
	}
	steps, text, ch, stop := turn.listen()
	defer stop()
	if steps != "" {
		send(appEvent{"step", map[string]any{"text": steps}})
	}
	if text != "" {
		send(appEvent{"text", map[string]any{"text": text}})
	}
	if ch == nil {
		turn.mu.Lock()
		final := turn.final
		turn.mu.Unlock()
		send(final)
		return
	}
	keep := time.NewTicker(15 * time.Second)
	defer keep.Stop()
	ended := false // its done or failed was sent
	for {
		select {
		case e, open := <-ch:
			if !open {
				// Closed after its end: sent already, unless this listener
				// could not keep up and missed it.
				turn.mu.Lock()
				final, done := turn.final, turn.done
				turn.mu.Unlock()
				if done && !ended {
					send(final)
				}
				return
			}
			send(e)
			ended = ended || e.Kind == "done" || e.Kind == "failed"
		case <-keep.C:
			fmt.Fprint(w, ": working\n\n")
			flush()
		case <-r.Context().Done():
			return
		}
	}
}

// appAgent is an agent the app offers a chat with.
type appAgent struct {
	ID          string `json:"id"` // <unit>/<agent>
	Name        string `json:"name"`
	Description string `json:"description"`
	Wide        bool   `json:"wide"` // for all of Garrison: beside every page, not in a unit
}

// unitAgents is an Agents that reads a unit's agents in one go.
type unitAgents interface {
	InUnit(ctx context.Context, unit string) ([]agents.Agent, error)
}

// appAgents: GET /app/agents?unit=U: the agents the person may talk to in
// unit U, as they work there: every one of garrison's that is not Wide.
// Without unit: the Wide ones, as they work in garrison.
func (s *Server) appAgents(w http.ResponseWriter, r *http.Request) {
	person, _, ok := s.appPerson(w, r)
	if !ok {
		return
	}
	unit := r.URL.Query().Get("unit")
	list, err := s.Agents.All(r.Context())
	if err != nil {
		log.Printf("agents: app agents: %v", err)
		apiError(w, http.StatusBadGateway, "cannot list the agents")
		return
	}
	// The unit's agents in one read where the source can: each Get reads
	// every definition and the unit's grants again, and seven of them, one
	// after another on a busy Git server, took longer than the API waits (20 s).
	get := func(id string) (agents.Agent, bool, error) { return s.Agents.Get(r.Context(), id) }
	if in, ok := s.Agents.(unitAgents); ok && unit != "" {
		found, err := in.InUnit(r.Context(), unit)
		if err != nil {
			log.Printf("agents: app agents of %s: %v", unit, err)
			apiError(w, http.StatusBadGateway, "cannot list the agents")
			return
		}
		get = func(id string) (agents.Agent, bool, error) {
			for _, a := range found {
				if a.ID() == id {
					return a, true, nil
				}
			}
			return agents.Agent{}, false, nil
		}
	}
	out := []appAgent{}
	for _, def := range list {
		if def.Unit != agents.PlatformUnit || def.Wide != (unit == "") {
			continue
		}
		a := def
		if unit != "" {
			found := false
			if a, found, err = get(unit + "/" + def.Name); err != nil || !found {
				continue
			}
		}
		if s.Git != nil {
			if ok, err := s.Git.CanUse(r.Context(), &a, person); err != nil || !ok {
				continue
			}
		}
		out = append(out, appAgent{ID: a.ID(), Name: a.DisplayName(), Description: a.Description, Wide: a.Wide})
	}
	writeJSON(w, out)
}

// ErrAppBusy: the agent is still answering in that chat.
var ErrAppBusy = errors.New("the agent is still answering here; wait for its answer")

// handOver is a task an agent hands over into a person's chat in the app:
// Prompt, its whole task, is what the asked agent is given in place of the
// message shown; Run, the asking turn's run as the asked agent's would be
// (its chain of agents, the chain of command it follows and how that
// merges, its trace), so the first turn keeps them, as it would outside
// the app. The person's own messages after it start turns of their own.
type handOver struct {
	Prompt string
	Run    sandbox.Run
	// Woken: no hand-over but a late answer the agent goes on with (wake):
	// nothing is stored as the person's message, who said nothing.
	Woken bool
}

// startAppTurn stores text as the person's message in chat id and starts
// the agent's turn on it; an HTTP status with the error. from, if not
// nil, is a hand-over the turn carries out; pictures are JPEGs sent with it.
func (s *Server) startAppTurn(ctx context.Context, note string, person gateway.Person, id int64, text string, from *handOver, pictures ...[]byte) (*appTurn, int, error) {
	if s.Chats == nil {
		return nil, http.StatusNotFound, errors.New("chats are not kept here")
	}
	chat, found, err := s.Chats.ChatOf(ctx, id, person.Name)
	if err != nil {
		log.Printf("agents: %s: chat %d: %v", person.Name, id, err)
		return nil, http.StatusBadGateway, errors.New("cannot read the chat")
	}
	if !found {
		return nil, http.StatusNotFound, errors.New("no such chat")
	}
	agent, found, err := s.Agents.Get(ctx, chat.Agent)
	if err != nil {
		return nil, http.StatusBadGateway, errors.New("cannot read the agent")
	}
	if !found {
		return nil, http.StatusNotFound, fmt.Errorf("no agent %s any more", chat.Agent)
	}
	if s.Git != nil {
		ok, err := s.Git.CanUse(ctx, &agent, person)
		if err != nil {
			return nil, http.StatusBadGateway, errors.New("cannot read the unit's members")
		}
		if !ok {
			return nil, http.StatusForbidden, fmt.Errorf("in %s, %s is for the people of %s; ask one of its admins to add you to members.yaml", agent.Unit, agent.Name, agent.Unit)
		}
	}
	if s.stopping.Load() {
		return nil, http.StatusServiceUnavailable, errors.New("the agent service is restarting; try again in a minute")
	}

	s.appRuns.mu.Lock()
	if s.appRuns.runs == nil {
		s.appRuns.runs = map[int64]*appTurn{}
	}
	if s.appRuns.runs[id] != nil {
		s.appRuns.mu.Unlock()
		return nil, http.StatusConflict, ErrAppBusy
	}
	turn := &appTurn{}
	s.appRuns.runs[id] = turn
	s.appRuns.mu.Unlock()

	var pics []events.ChatPicture
	history, err := s.Chats.ChatMessages(ctx, id)
	if err == nil && (from == nil || !from.Woken) { // woken, the person said nothing
		var mid int64
		mid, err = s.Chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatPerson, Text: text})
		for _, j := range pictures {
			if err != nil {
				break
			}
			pic := events.ChatPicture{Chat: id, Message: mid, JPEG: j}
			pic.ID, err = s.Chats.AddChatPicture(ctx, pic)
			pics = append(pics, pic)
		}
	}
	if err != nil {
		s.endAppTurn(id, turn)
		return nil, http.StatusBadGateway, errors.New("cannot store the message")
	}
	s.Chats.SetChatWorking(ctx, id, true)

	messages := make([]Message, 0, len(history)+1)
	for _, m := range history {
		role := "user"
		if m.Role == events.ChatAgent {
			role = "assistant"
		}
		messages = append(messages, Message{Role: role, Content: s.withPictures(ctx, m.Text, m.Pictures)})
	}
	prompt := text
	if from != nil {
		prompt = from.Prompt
	}
	messages = append(messages, Message{Role: "user", Content: prompt})

	// The turn outlives the request that started it.
	go s.runAppTurn(context.WithoutCancel(ctx), note, person, chat, agent, messages, turn, from, pics)
	return turn, 0, nil
}

// endAppTurn frees chat id for its next message, if turn still holds it.
func (s *Server) endAppTurn(id int64, turn *appTurn) {
	s.appRuns.mu.Lock()
	if s.appRuns.runs[id] == turn {
		delete(s.appRuns.runs, id)
	}
	s.appRuns.mu.Unlock()
}

// runAppTurn runs the agent's turn in chat and stores its answer.
func (s *Server) runAppTurn(ctx context.Context, note string, person gateway.Person, chat events.Chat, agent agents.Agent, messages []Message, turn *appTurn, from *handOver, pics []events.ChatPicture) {
	defer s.endAppTurn(chat.ID, turn)
	ctx, cancel := context.WithTimeout(ctx, s.turnTimeout(agent))
	defer cancel()
	out := &appOut{turn: turn}
	if len(pics) > 0 {
		last := &messages[len(messages)-1]
		last.Content = s.withPictures(ctx, last.Text(), s.lookAt(ctx, pics, out.reasoning))
	}
	key := AppChatPrefix + strconv.FormatInt(chat.ID, 10)
	var err error
	var rounds int
	if s.Sandboxes != nil {
		run := sandbox.Run{Note: note, StartedBy: "person", Chain: []string{agent.ID()}, Admin: person.Admin, Show: out.reasoning,
			Task: messages[len(messages)-1].Text()}
		if from != nil {
			h := from.Run
			run.StartedBy, run.Chain, run.Merge, run.Follows, run.Parent = h.StartedBy, h.Chain, h.Merge, h.Follows, h.Parent
			run.Owner, run.Answered, run.Woken = h.Owner, h.Answered, h.Woken
		}
		msg := func(fresh bool) (string, []sandbox.Image) { return promptFrom(messages, fresh) }
		rounds, err = s.sandboxTurn(ctx, run, person.Name, key, key+"\x00"+agent.ID(), agent, msg, out)
	} else {
		rounds, err = s.turn(ctx, note, agent, messages, out)
	}
	answer := out.answer()
	if err != nil {
		log.Printf("agents: %s: %s: chat %s: %v", person.Name, agent.ID(), key, err)
		if answer != "" {
			answer += "\n\n"
		}
		answer += stoppedText(err)
	}
	log.Printf("agents: %s: %s: chat %s: %d tool calls", person.Name, agent.ID(), key, rounds)
	turn.mu.Lock()
	steps := turn.steps.String()
	turn.mu.Unlock()
	store := context.WithoutCancel(ctx)
	mid, serr := s.Chats.AddChatMessage(store, events.ChatMessage{Chat: chat.ID, Role: events.ChatAgent, Text: answer, Steps: steps})
	s.Chats.SetChatWorking(store, chat.ID, false)
	// Free before the answer is said to be done: who replies to it at once
	// is not told that the agent is still answering.
	s.endAppTurn(chat.ID, turn)
	if serr != nil {
		log.Printf("agents: %s: chat %s: cannot store the answer: %v", person.Name, key, serr)
		turn.send(appEvent{"failed", map[string]any{"error": "the answer could not be stored"}})
		return
	}
	// The next steps it offered (suggest), as buttons under the answer.
	next := s.next.get(key)
	if next == nil {
		next = []string{}
	}
	turn.send(appEvent{"done", map[string]any{"id": strconv.FormatInt(mid, 10), "text": answer, "steps": steps, "next": next}})
}

// handOverInApp starts the person's chat with target in the app, its
// first message the task an agent hands over from the app's chat (said
// shows it to the person, prompt is what target is given), and runs
// target's turn there. It returns the chat's address in the app.
func (s *Server) handOverInApp(ctx context.Context, note string, person gateway.Person, target agents.Agent, said string, from *handOver) (string, error) {
	id, err := s.Chats.MakeChat(ctx, events.Chat{Person: person.Name, Agent: target.ID()})
	if err != nil {
		return "", errors.New("cannot start the chat")
	}
	if _, _, err := s.startAppTurn(ctx, note, person, id, said, from); err != nil {
		return "", err
	}
	return fmt.Sprintf("https://app.garrison.%s/u/%s/%s?chat=%d", s.Domain, target.Unit, target.Name, id), nil
}
