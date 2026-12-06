package events

// New events, as they are recorded, for whoever follows the feed live (the
// dashboard's stream, docs/spec.md "Live updates"): Postgres notifies the
// channel Channel on every insert into events, whichever service recorded
// it, and a Listener calls its function then. It says only that there is
// something new: each follower reads what it may see after its last ID, so
// the visibility rules stay in one place (List).

import (
	"context"
	"log"
	"sync"
	"time"
)

// Channel is the Postgres channel new events are notified on.
const Channel = "garrison_events"

// notifySchema makes the trigger once: every service opens the database,
// and replacing it each time raced between them.
const notifySchema = `
DO $do$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'events_notify') THEN
    CREATE OR REPLACE FUNCTION garrison_event_notify() RETURNS trigger AS $f$
    BEGIN
      PERFORM pg_notify('` + Channel + `', NEW.id::text);
      RETURN NULL;
    END $f$ LANGUAGE plpgsql;
    CREATE TRIGGER events_notify AFTER INSERT ON events FOR EACH ROW EXECUTE FUNCTION garrison_event_notify();
  END IF;
END $do$;
`

// Listener calls fn whenever events are recorded, until ctx ends. A call
// may stand for several events, and may come with none new (after a
// reconnect, when some may have been missed): fn reads what is new itself.
type Listener interface {
	Listen(ctx context.Context, fn func())
}

// Listen calls fn for each notification on Channel, on a connection of its
// own, until ctx ends or the connection fails; then it returns the error.
func (p *Postgres) Listen(ctx context.Context, fn func()) error {
	conn, err := p.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	// Anything recorded while it was not listening is read now.
	fn()
	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			// The connection may be in the middle of a notification: it is
			// not given back to the pool.
			conn.Hijack().Close(context.Background())
			return err
		}
		fn()
	}
}

// Listen follows the database while it answers, connecting again after a
// failure, until ctx ends.
func (l *Lazy) Listen(ctx context.Context, fn func()) {
	for ctx.Err() == nil {
		pg, err := l.get(ctx)
		if err == nil {
			err = pg.Listen(ctx, fn)
			if ctx.Err() == nil {
				log.Printf("events: listening: %v", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// Listen on Memory calls fn after each event it keeps.
func (m *Memory) Listen(ctx context.Context, fn func()) {
	m.mu.Lock()
	id := m.nextListener
	m.nextListener++
	if m.listeners == nil {
		m.listeners = map[int]func(){}
	}
	m.listeners[id] = fn
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	delete(m.listeners, id)
	m.mu.Unlock()
}

// notify calls Memory's listeners; m.mu is not held.
func (m *Memory) notify() {
	m.mu.Lock()
	fns := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		fns = append(fns, fn)
	}
	m.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Hub shares one Listener among many followers: each gets a channel that
// receives a value when something new may be there, never blocking the
// others. It starts listening with its first follower.
type Hub struct {
	Source Listener

	mu        sync.Mutex
	started   bool
	followers map[chan struct{}]bool
}

// Follow returns a channel told of new events, and the function that ends
// following.
func (h *Hub) Follow() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.followers == nil {
		h.followers = map[chan struct{}]bool{}
	}
	h.followers[ch] = true
	if !h.started && h.Source != nil {
		h.started = true
		go h.Source.Listen(context.Background(), h.tell)
	}
	return ch, func() {
		h.mu.Lock()
		delete(h.followers, ch)
		h.mu.Unlock()
	}
}

// tell wakes every follower; one that has not read the last word yet keeps
// it, which says the same.
func (h *Hub) tell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.followers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
