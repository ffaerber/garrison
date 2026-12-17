// Package hooks wakes the control plane's loops when something changes in
// Git. Each process follows the Git server's event stream; an event wakes
// the loops at once instead of at their next tick. The ticks stay, for
// while the stream is down.
package hooks

import (
	"context"
	"log"
	"sync"
	"time"

	"garrison/control-plane/internal/gitserver"
)

// Wake fans one signal out to several loops. A loop's pending wake-up is
// kept until it reads it, and several signals in the meantime count as one.
type Wake struct {
	mu   sync.Mutex
	subs []chan struct{}
}

// Subscribe returns a channel that receives after each Poke.
func (w *Wake) Subscribe() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := make(chan struct{}, 1)
	w.subs = append(w.subs, c)
	return c
}

// Poke wakes every subscriber without waiting for it.
func (w *Wake) Poke() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Sleep waits for interval, a wake-up on c (which may be nil), or ctx's end.
// It returns false when ctx ended.
func Sleep(ctx context.Context, interval time.Duration, c <-chan struct{}) bool {
	t := time.NewTimer(interval)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-c:
	}
	return true
}

// Follow reads the Git server's events until ctx ends: each pokes wake
// and goes to on (nil: none), which must not block for long. A stream
// that breaks is followed again from where it was, after retry.
func Follow(ctx context.Context, git *gitserver.Client, wake *Wake, retry time.Duration, on func(gitserver.Event)) {
	var since int64
	for ctx.Err() == nil {
		var err error
		since, err = git.Events(ctx, since, func(e gitserver.Event) {
			wake.Poke()
			if on != nil {
				on(e)
			}
		})
		if ctx.Err() != nil {
			return
		}
		log.Printf("hooks: the Git server's events: %v; again in %s", err, retry)
		// Whatever happened meanwhile, the loops look once more.
		wake.Poke()
		if !Sleep(ctx, retry, nil) {
			return
		}
	}
}
