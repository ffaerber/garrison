package gitserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// sseEvents reads n Server-Sent Events from GET /v1/events as the
// platform, sending lastID as Last-Event-ID when it is not empty.
func sseEvents(t *testing.T, ts *testServer, query, lastID string, n int) (string, []string) {
	t.Helper()
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(c, "GET", ts.http.URL+"/v1/events"+query, nil)
	req.Header.Set("Authorization", "Bearer key")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ids []string
	err = readSSE(resp.Body, func(id, data string) {
		var e Event
		if json.Unmarshal([]byte(data), &e) != nil || fmt.Sprint(e.ID) != id {
			t.Errorf("event %s: data %q", id, data)
		}
		ids = append(ids, id)
		if len(ids) == n {
			cancel()
		}
	})
	if len(ids) < n {
		t.Fatalf("%d events of %d: %v", len(ids), n, err)
	}
	return resp.Header.Get("Content-Type"), ids
}

func TestEventsAreServerSentEvents(t *testing.T) {
	ts := newServer(t)
	for _, b := range []string{"one", "two", "three"} {
		if _, err := ts.c.As("alice").MakeBranch(ctx, "todo", "app", b, "main"); err != nil {
			t.Fatal(err)
		}
	}
	kept := ts.Events.Recent(0)
	if len(kept) < 3 {
		t.Fatalf("%d events kept", len(kept))
	}
	ctype, all := sseEvents(t, ts, "?since=-1", "", len(kept))
	if !strings.HasPrefix(ctype, "text/event-stream") {
		t.Fatalf("Content-Type %q", ctype)
	}
	// A client that connects again sends the last ID it got and gets
	// only what came after it.
	from := all[len(all)-3]
	_, rest := sseEvents(t, ts, "", from, 2)
	if rest[0] != all[len(all)-2] || rest[1] != all[len(all)-1] {
		t.Fatalf("after %s: %v, want the last two of %v", from, rest, all)
	}
}

func TestTheEventLinesAreSSE(t *testing.T) {
	ts := newServer(t)
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(c, "GET", ts.http.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go func() {
		time.Sleep(100 * time.Millisecond)
		ts.c.As("alice").MakeBranch(ctx, "todo", "app", "dev", "main")
	}()
	sc := bufio.NewScanner(resp.Body)
	var lines []string
	for sc.Scan() && len(lines) < 6 {
		if l := sc.Text(); l != "" {
			lines = append(lines, l)
		}
		if len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "data: ") {
			break
		}
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"retry: ", "\nid: ", "\nevent: branch_created\n", "\ndata: {"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the stream does not hold %q:\n%s", want, got)
		}
	}
}

func TestASlowListenerIsCutOff(t *testing.T) {
	h := NewHub()
	ch, _, stop := h.Subscribe(0)
	defer stop()
	for i := 0; i < 300; i++ { // more than its buffer holds
		h.Publish(Event{Kind: EvPush})
	}
	n := 0
	for range ch {
		n++
	}
	if n != 256 {
		t.Fatalf("got %d events before the end, want the 256 buffered", n)
	}
	// What it missed is still kept, for when it connects again.
	if len(h.Recent(0)) != 300 {
		t.Fatalf("%d kept", len(h.Recent(0)))
	}
}
