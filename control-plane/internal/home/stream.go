package home

// The live feed: GET /api/stream is a stream of Server-Sent Events, each a
// feed event the person may see, as it is recorded, oldest first. It takes
// the feed's filters (ns, view, q) and starts after the event ?after=, or
// Last-Event-ID when the browser connects again, or else now. Sending stays
// REST: the stream only tells. The front end (through the API's
// /v1/stream) and the end-to-end tests follow it instead of asking again and again. After each read it
// sends the comment ": upto N": every event up to N that the person may see
// has been sent, so a test can tell that someone was not told of an event
// without waiting a while.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"garrison/control-plane/internal/events"
)

// How a stream behaves: it ends after streamFor, and the browser connects
// again (EventSource does by itself, with Last-Event-ID); the person's
// rights are read again before each read of the feed; it reads the feed every streamPoll even without a
// notification, in case one was missed; and it sends a comment every
// streamPing, so proxies keep it open.
var (
	streamFor  = 15 * time.Minute
	streamPoll = 30 * time.Second
	streamPing = 25 * time.Second
)

// streamBatch is the most events one read sends. A follower further behind
// gets the newest and the event "reset": it reloads what it shows.
const streamBatch = 500

func (s *Server) stream(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported here", http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	q, _ := query(r, v)
	q.Before = 0
	after := q.After
	if id, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && id > 0 {
		after = id
	}
	// Followed before reading where to start: nothing recorded in between
	// is missed.
	s.hubOnce.Do(func() {
		if l, ok := s.Events.(events.Listener); ok {
			s.hub.Source = l
		}
	})
	news, stop := s.hub.Follow()
	defer stop()
	if after == 0 && r.URL.Query().Get("after") == "" && r.Header.Get("Last-Event-ID") == "" {
		latest := q
		latest.Limit = 1
		es, err := s.Events.List(ctx, latest)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if len(es) > 0 {
			after = es[0].ID
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "retry: 3000\n: after %d\n\n", after)
	fl.Flush()

	send := func() error {
		// The person's rights are read again each time (at most every 20
		// seconds, from the cache): someone who left a unit is not told
		// of its events for as long as the stream lasts.
		if v.Person != "" {
			now, err := s.visibility(ctx, v.Person)
			if err != nil {
				return err
			}
			q.Visibility = now
		}
		// The newest event of all, read first: whatever this read leaves
		// out up to it, the person does not see.
		upto := after
		if newest, err := s.Events.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Limit: 1}); err == nil && len(newest) > 0 && newest[0].ID > upto {
			upto = newest[0].ID
		}
		q.After, q.Limit = after, streamBatch
		es, err := s.Events.List(ctx, q)
		if err != nil {
			return err
		}
		if len(es) == streamBatch {
			fmt.Fprintf(w, "id: %d\nevent: reset\ndata: {}\n\n", es[0].ID)
		}
		for i := len(es) - 1; i >= 0; i-- { // oldest first
			b, err := json.Marshal(es[i])
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "id: %d\nevent: event\ndata: %s\n\n", es[i].ID, b)
		}
		if len(es) > 0 {
			after = es[0].ID
		}
		if len(es) < streamBatch && upto > after {
			after = upto
		}
		// Comments are not events: EventSource skips them; a test reads
		// them to know a person was not told of an event up to here.
		fmt.Fprintf(w, ": upto %d\n\n", after)
		fl.Flush()
		return nil
	}
	if err := send(); err != nil {
		return
	}
	poll, ping := time.NewTicker(streamPoll), time.NewTicker(streamPing)
	defer poll.Stop()
	defer ping.Stop()
	end := time.NewTimer(streamFor)
	defer end.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case <-news:
			if send() != nil {
				return
			}
		case <-poll.C:
			if send() != nil {
				return
			}
		}
	}
}
