package agentapi

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/textcut"
)

// Interrupted runs: when the agent service stops (a restart, a deploy of the
// control plane), the turns it was running stop with it, and nothing would
// ever finish them: their traces stayed "running" and the person got no
// answer. When it starts again, it ends them as failed and tells their
// people: in the unit's channel, naming them, for a turn there, and in the
// feed for every one, so they know to ask again.

// Stop marks the agent service as stopping (a signal): turns that fail from
// then on were cut off by it, and stay running for the next start, which
// ends them and tells their people. A turn that fails while the service
// stops ends itself as failed otherwise (its sandbox goes away), and its
// person would never hear of it.
func (s *Server) Stop() { s.stopping.Store(true) }

// Stopping tells whether Stop was called.
func (s *Server) Stopping() bool { return s.stopping.Load() }

// Interrupter ends the turns left running (events.Postgres).
type Interrupter interface {
	Interrupted(ctx context.Context, started time.Time, why string) ([]events.Trace, error)
}

// InterruptedWhy is what an interrupted turn's trace and events say.
const InterruptedWhy = "Cut off: the agent service restarted while this ran (a restart or an update of Garrison). It did not finish; what it did before, such as a change it proposed, stays. Ask again."

// ReportInterrupted ends the turns left running from before this start of
// the agent service and tells their people. The database may not answer
// yet right after a start: it tries again every 5 seconds, for up to 10
// minutes; turns begun meanwhile are this start's own and left alone.
func (s *Server) ReportInterrupted(ctx context.Context, store Interrupter) {
	started := time.Now()
	var list []events.Trace
	deadline := time.Now().Add(10 * time.Minute)
	for {
		var err error
		list, err = store.Interrupted(ctx, started, InterruptedWhy)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			log.Printf("interrupted: cannot end the turns left running: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	// The chats whose own turn (a person's, a routine's) was cut off too.
	asking := map[string]bool{}
	for _, t := range list {
		if !strings.HasPrefix(t.StartedBy, "agent ") {
			asking[t.Chat] = true
		}
	}
	for _, t := range list {
		// A turn another agent asked for is part of the one that asked:
		// that one is told, once. Unless the asker's turn had ended before,
		// having stopped waiting (answerLater): then nobody else tells the
		// person, who was promised the answer.
		asked := strings.HasPrefix(t.StartedBy, "agent ")
		if asked && (asking[t.Chat] || t.Chat == "") {
			continue
		}
		task := taskLine(t.Task, 160)
		log.Printf("interrupted: %s for %s (%s): %s", t.Agent, t.Person, t.StartedBy, task)
		if s.Events != nil {
			ev := events.Event{Source: events.SourceAgents, Kind: events.KindInterrupted, Status: events.StatusFailed,
				Unit: t.Unit, Actor: t.Person, Agent: t.Agent, StartedBy: t.StartedBy,
				Title:  fmt.Sprintf("%s's work for %s was cut off by a restart: ask again", t.Agent, t.Person),
				Detail: "It was asked: " + task, Key: fmt.Sprintf("interrupted:%d", t.ID)}
			if t.Shared {
				ev.Audience = events.AudienceMembers
			}
			s.Events.Record(ctx, ev)
		}
		// In the app's chat it was asked in, the person reads why it stopped,
		// and the chat is no longer busy: its turn ran in the service that
		// stopped, which never said it ended.
		id, isApp := strings.CutPrefix(t.Chat, AppChatPrefix)
		if n, err := strconv.ParseInt(id, 10, 64); isApp && err == nil && s.Chats != nil {
			if err := s.Chats.SetChatWorking(ctx, n, false); err != nil {
				log.Printf("interrupted: chat %d: %v", n, err)
			}
		}
		if !isApp || s.Poster == nil || t.Person == "" {
			continue
		}
		// What its tools did before stays (a change proposed, a file
		// written): the person is not told that nothing happened.
		text := fmt.Sprintf("I was cut off before I could finish: Garrison restarted while I worked on %q. What I did before stays (a change I proposed, for one), the rest did not happen: look at my changes, then ask me again.", task)
		if asked {
			text = fmt.Sprintf("%s was cut off before it could finish what %s asked of it for you (%q): Garrison restarted. Its answer will not come; what it did before stays. Please ask again.",
				t.Agent, strings.TrimPrefix(t.StartedBy, "agent "), task)
		}
		if _, err := s.Poster.Post(ctx, gateway.Post{Agent: t.Agent, Channel: t.Chat, Mention: t.Person, Text: text}); err != nil {
			log.Printf("interrupted: %s: post: %v", t.Agent, err)
		}
	}
}

// taskLine is the first line of a task that says something, cut to n bytes.
func taskLine(s string, n int) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > n {
				l = textcut.To(l, n) + "…"
			}
			return l
		}
	}
	return ""
}
