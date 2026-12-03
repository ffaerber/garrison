package agentapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// interruptStore gives back the turns left running, after failing first,
// as a database that is not up yet right after a start.
type interruptStore struct {
	fails int
	turns []events.Trace
	why   string
}

func (s *interruptStore) Interrupted(_ context.Context, started time.Time, why string) ([]events.Trace, error) {
	if time.Since(started) > time.Minute {
		return nil, errors.New("started long ago")
	}
	if s.fails > 0 {
		s.fails--
		return nil, errors.New("connection refused")
	}
	s.why = why
	return s.turns, nil
}

// Turns cut off by a restart are ended and their people told: in the
// channel for a turn there, naming them; in the feed for each; never for
// the turn another agent asked for, which the asking one covers.
func TestInterruptedTurnsAreReported(t *testing.T) {
	poster := &fakePoster{}
	var feed events.Memory
	s := &Server{Poster: poster, Events: &feed}
	store := &interruptStore{fails: 1, turns: []events.Trace{
		{ID: 4, Unit: "superfreeeze", Agent: "superfreeeze/coder", Person: "alice", Chat: "channel:c1", StartedBy: "person", Shared: true,
			Task: "alice: coder Update the news page freeze-dryers\nmore"},
		{ID: 5, Unit: "superfreeeze", Agent: "superfreeeze/scout", Person: "alice", Chat: "channel:c1", StartedBy: "agent superfreeeze/coder", Shared: true, Task: "Find news"},
		{ID: 6, Unit: "lab", Agent: "lab/sentry", Person: "bob", Chat: "chat-9", StartedBy: "person", Task: "why is it down?"},
	}}
	s.ReportInterrupted(context.Background(), store)
	if store.why != InterruptedWhy {
		t.Errorf("why: %q", store.why)
	}
	if len(poster.posts) != 1 || poster.posts[0].Channel != "c1" || poster.posts[0].Mention != "alice" || poster.posts[0].Agent != "superfreeeze/coder" ||
		!strings.Contains(poster.posts[0].Text, `"alice: coder Update the news page freeze-dryers"`) || !strings.Contains(poster.posts[0].Text, "ask me again") {
		t.Errorf("posts: %+v", poster.posts)
	}
	var said []string
	for _, e := range feed.All() {
		said = append(said, e.Kind+" "+e.Status+" "+e.Audience+": "+e.Title)
	}
	if strings.Join(said, "\n") != "interrupted failed members: superfreeeze/coder's work for alice was cut off by a restart: ask again\ninterrupted failed : lab/sentry's work for bob was cut off by a restart: ask again" {
		t.Errorf("feed:\n%s", strings.Join(said, "\n"))
	}
}
