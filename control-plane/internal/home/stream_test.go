package home

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
			case line == "" && cur.kind != "":
				out <- cur
				cur = sse{}
			}
		}
	}()
	return out
}

// next is the next event of ch, or fails after a few seconds.
func next(t *testing.T, ch <-chan sse) sse {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("the stream ended")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event within 5 s")
	}
	return sse{}
}

// The stream sends each new event the person may see, as it is recorded,
// with its ID: nothing from before it began, nothing of a repo they may
// not see, and from where it stopped when the browser connects again.
func TestTheLiveStream(t *testing.T) {
	was := streamPoll
	streamPoll = time.Hour // only notifications wake it here
	s, m := server()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { streamPoll = was; srv.CloseClientConnections(); srv.Close() })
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
