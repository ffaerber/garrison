package home

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// sse is one Server-Sent Event as the stream wrote it.
type sse struct {
	id, kind string
	event    events.Event
}

// follow opens the stream at path as who, with Last-Event-ID last if set,
// and sends each event it reads on the channel until the stream ends.
func follow(t *testing.T, srv *httptest.Server, who, path, last string) <-chan sse {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // the streams end with the test, before the server closes
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	req.Header.Set(UserHeader, who)
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := make(chan sse, 100)
	go func() {
		defer resp.Body.Close()
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var cur sse
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.kind = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &cur.event)
			case strings.HasPrefix(line, ": upto "):
				out <- sse{id: strings.TrimPrefix(line, ": upto "), kind: "upto"}
			case line == "" && cur.kind != "":
				out <- cur
				cur = sse{}
			}
		}
	}()
	return out
}

// next is the next event of ch, past the comments saying how far it is,
// or fails after a few seconds.
func next(t *testing.T, ch <-chan sse) sse {
	t.Helper()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("the stream ended")
			}
			if e.kind == "upto" {
				continue
			}
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no event within 5 s")
		}
	}
}

// passes reads ch until it says it is up to the event id, failing if it
// sends an event before.
func passes(t *testing.T, ch <-chan sse, id string) {
	t.Helper()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("the stream ended")
			}
			if e.kind != "upto" {
				t.Fatalf("sent %+v before it was up to %s", e, id)
			}
			if e.id == id {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("not up to %s within 5 s", id)
		}
	}
}

// The stream sends each new event the person may see, as it is recorded,
// with its ID: nothing from before it began, nothing of a repo they may
// not see, and from where it stopped when the browser connects again.
func TestTheLiveStream(t *testing.T) {
	was := streamPoll
	streamPoll = time.Hour // only notifications wake it here
	s, m := server()
	srv := httptest.NewServer(s.Handler())
	// Closed first: Close waits for the streams, which read streamPoll.
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); streamPoll = was })
	ctx := context.Background()

	dave := follow(t, srv, "dave", "/api/stream", "")
	alice := follow(t, srv, "alice", "/api/stream?view=deploys", "")
	time.Sleep(100 * time.Millisecond) // both follow
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPush, Unit: "todo", Repo: "secret", Title: "alice pushed to secret again"})
	m.Record(ctx, events.Event{Source: events.SourceDeployer, Kind: events.KindDeploy, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: "m2", Title: "deployed todo/app@m2"})
	got := next(t, dave)
	if got.kind != "event" || got.event.Title != "deployed todo/app@m2" || got.id != "6" || got.event.ID != 6 {
		t.Errorf("dave got %+v, not the deploy he may see", got)
	}
	// The feed's filters hold: alice, following deploys, sees no push.
	if got := next(t, alice); got.event.Kind != events.KindDeploy || got.id != "6" {
		t.Errorf("alice got %+v", got)
	}
	// From where it stopped: what came while away, oldest first.
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPRMerged, Status: events.StatusOK, Unit: "todo", Repo: "app", PR: 4, Title: "carol merged #4"})
	m.Record(ctx, events.Event{Source: events.SourceDeployer, Kind: events.KindDeploy, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: "m3", Title: "deployed todo/app@m3"})
	again := follow(t, srv, "dave", "/api/stream", "6")
	if a, b := next(t, again), next(t, again); a.event.Title != "carol merged #4" || b.event.Title != "deployed todo/app@m3" {
		t.Errorf("after a reconnect: %+v, %+v", a, b)
	}
	// What dave may not see he is never sent, and the stream says it is
	// past it: a test need not wait to know he was not told.
	quiet := follow(t, srv, "dave", "/api/stream", "")
	passes(t, quiet, "8")
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPush, Unit: "todo", Repo: "secret", Title: "alice pushed to secret, once more"})
	passes(t, quiet, "9")
	// ?after= starts from an event: everything of dave's after the first.
	all := follow(t, srv, "dave", "/api/stream?after=1", "")
	if a := next(t, all); a.event.ID != 3 {
		t.Errorf("after=1 starts with %+v", a)
	}
	if w := get(s, "", "/api/stream"); w.Code != http.StatusUnauthorized {
		t.Errorf("without a person: %d", w.Code)
	}
}

// A stream ends after a while, so the browser connects again and the
// person's rights are read anew.
func TestAStreamEnds(t *testing.T) {
	was := streamFor
	streamFor = 50 * time.Millisecond
	defer func() { streamFor = was }()
	s, _ := server()
	w := get(s, "dave", "/api/stream")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "retry: 3000") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

// rights is an Access whose answer changes while a stream is open.
type rights struct {
	mu sync.Mutex
	v  events.Visibility
}

func (r *rights) Visibility(_ context.Context, who string) (events.Visibility, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.v
	v.Person = who
	return v, nil
}

// Someone who leaves a unit is no longer told of its events, though their
// stream stays open: it reads their rights again, once the cache is old.
func TestAStreamFollowsRights(t *testing.T) {
	was := streamPoll
	streamPoll = time.Hour
	s, m := server()
	r := &rights{v: events.Visibility{Repos: map[string]bool{"todo/app": true}}}
	s.Access = r
	var mu sync.Mutex
	at := time.Now()
	s.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	srv := httptest.NewServer(s.Handler())
	// Closed first: Close waits for the streams, which read streamPoll.
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); streamPoll = was })
	ctx := context.Background()

	dave := follow(t, srv, "dave", "/api/stream", "")
	passes(t, dave, "4")
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPush, Unit: "todo", Repo: "app", Title: "pushed to app"})
	if got := next(t, dave); got.event.ID != 5 {
		t.Errorf("while in todo: %+v", got)
	}
	r.mu.Lock()
	r.v = events.Visibility{}
	r.mu.Unlock()
	mu.Lock()
	at = at.Add(time.Minute) // past the cache
	mu.Unlock()
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPush, Unit: "todo", Repo: "app", Title: "pushed to app again"})
	passes(t, dave, "6")
}
