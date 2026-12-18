package gitserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Event is something that happened in a repo, for the feed and to wake
// the deployer and the gateway.
type Event struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Unit   string    `json:"unit"`
	Repo   string    `json:"repo,omitempty"`
	Actor  string    `json:"actor,omitempty"`
	Branch string    `json:"branch,omitempty"`
	Before string    `json:"before,omitempty"`
	After  string    `json:"after,omitempty"`
	// Commits pushed, newest last, with their first lines.
	Commits []string `json:"commits,omitempty"`
	Change  int64    `json:"change,omitempty"`
	Title   string   `json:"title,omitempty"`
	Body    string   `json:"body,omitempty"`
	Head    string   `json:"head,omitempty"`
	Base    string   `json:"base,omitempty"`
	State   string   `json:"state,omitempty"`
	Context string   `json:"context,omitempty"`
	URL     string   `json:"url,omitempty"`
	Build   int64    `json:"build,omitempty"`
	From    string   `json:"from,omitempty"` // a move: unit/repo before
}

// Event kinds.
const (
	EvPush          = "push"
	EvBranchCreated = "branch_created"
	EvBranchDeleted = "branch_deleted"
	EvRepoCreated   = "repo_created"
	EvRepoDeleted   = "repo_deleted"
	EvRepoMoved     = "repo_moved"
	EvUnit          = "unit"
	EvChangeOpened  = "change_opened"
	EvChangeUpdated = "change_updated" // new commits on its head
	EvChangeEdited  = "change_edited"
	EvChangeClosed  = "change_closed"
	EvChangeMerged  = "change_merged"
	EvApproved      = "approved"
	EvRejected      = "changes_requested"
	EvReviewed      = "reviewed"
	EvComment       = "comment"
	EvCheck         = "check"
	EvBuild         = "build"
)

// Hub fans events out to the streams listening, and keeps the last ones
// so a listener that reconnects gets what it missed.
type Hub struct {
	mu   sync.Mutex
	next int64
	last []Event
	subs map[chan Event]struct{}
}

const hubKeep = 1000

// NewHub makes a hub. Its IDs start from the clock, so they keep growing
// when the server starts again and a listener's since stays meaningful.
func NewHub() *Hub {
	return &Hub{subs: map[chan Event]struct{}{}, next: time.Now().UnixMilli() * 1000}
}

// Publish sends e to everyone listening.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	e.ID = h.next
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	h.last = append(h.last, e)
	if len(h.last) > hubKeep {
		h.last = h.last[len(h.last)-hubKeep:]
	}
	for c := range h.subs {
		select {
		case c <- e:
		default:
			// A listener this far behind is cut off: its stream ends, and
			// it connects again from the last event it got, which the hub
			// still keeps.
			delete(h.subs, c)
			close(c)
		}
	}
}

// Subscribe listens from after the event since (0: only new ones; below
// 0: every event still kept, for a listener that just started).
func (h *Hub) Subscribe(since int64) (<-chan Event, []Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := make(chan Event, 256)
	h.subs[c] = struct{}{}
	var missed []Event
	if since != 0 {
		for _, e := range h.last {
			if since < 0 || e.ID > since {
				missed = append(missed, e)
			}
		}
	}
	return c, missed, func() {
		h.mu.Lock()
		if _, ok := h.subs[c]; ok {
			delete(h.subs, c)
			close(c)
		}
		h.mu.Unlock()
	}
}

// Recent lists the events kept, after since.
func (h *Hub) Recent(since int64) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Event
	for _, e := range h.last {
		if e.ID > since {
			out = append(out, e)
		}
	}
	return out
}

// streamEvents is GET /v1/events: every event as a Server-Sent Event,
// for as long as the caller listens: "id:" its ID, "event:" its kind,
// "data:" the Event as JSON. It starts after ?since=N (below 0: every event
// still kept), or after the Last-Event-ID a client that connects again
// sends; else with the next event. A comment every 15 seconds keeps the
// connection open. For the platform only.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		since, _ = strconv.ParseInt(v, 10, 64)
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			since = id
		}
	}
	ch, missed, stop := s.Events.Subscribe(since)
	defer stop()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	flush := func() {
		if fl != nil {
			fl.Flush()
		}
	}
	if _, err := io.WriteString(w, "retry: 2000\n\n"); err != nil {
		return nil
	}
	for _, e := range missed {
		if writeEvent(w, e) != nil {
			return nil
		}
	}
	flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case e, ok := <-ch:
			if !ok {
				return nil // too far behind: the client connects again
			}
			if writeEvent(w, e) != nil {
				return nil
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return nil
			}
		}
		flush()
	}
}

// writeEvent writes e as one Server-Sent Event.
func writeEvent(w io.Writer, e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, b)
	return err
}
