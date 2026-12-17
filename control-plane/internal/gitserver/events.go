package gitserver

import (
	"encoding/json"
	"net/http"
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
		default: // a listener this slow reconnects and catches up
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
		delete(h.subs, c)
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

// streamEvents is GET /v1/events?since=N: every event as a line of JSON,
// for as long as the caller listens; a blank line every 15 seconds keeps
// the connection open. For the platform only.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request, c *Caller) error {
	if !c.Platform {
		return ErrForbidden
	}
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		json.Unmarshal([]byte(v), &since)
	}
	ch, missed, stop := s.Events.Subscribe(since)
	defer stop()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	for _, e := range missed {
		enc.Encode(e)
	}
	if fl != nil {
		fl.Flush()
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case e := <-ch:
			if err := enc.Encode(e); err != nil {
				return nil
			}
		case <-tick.C:
			if _, err := w.Write([]byte("\n")); err != nil {
				return nil
			}
		}
		if fl != nil {
			fl.Flush()
		}
	}
}
