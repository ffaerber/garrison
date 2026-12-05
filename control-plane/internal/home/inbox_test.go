package home

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
)

// What is broken is what failed last: a later success clears it, as does
// work going on; a resolved alert is gone, a firing one stays; the
// platform's own is for root admins.
func TestOnlyWhatIsStillBroken(t *testing.T) {
	es := []events.Event{ // newest first
		{ID: 9, Kind: events.KindPipeline, Unit: "todo", Repo: "app", Status: events.StatusOK},
		{ID: 8, Kind: events.KindDeploy, Unit: "todo", Repo: "quotes", Status: events.StatusFailed},
		{ID: 7, Kind: events.KindAlert, Unit: "todo", Key: "alert:a:1~1", Status: events.StatusOK},
		{ID: 6, Kind: events.KindAlert, Unit: "todo", Key: "alert:b:2", Status: events.StatusFailed},
		{ID: 5, Kind: events.KindPipeline, Unit: "todo", Repo: "app", Status: events.StatusFailed},
		{ID: 4, Kind: events.KindAlert, Unit: "todo", Key: "alert:a:1", Status: events.StatusFailed},
		{ID: 12, Kind: events.KindDeploy, Unit: "news", Repo: "site", Status: events.StatusOK},
		{ID: 11, Kind: events.KindDeploy, Unit: "news", Status: events.StatusFailed}, // its config, before it was there
		{ID: 10, Kind: events.KindDeploy, Status: events.StatusOK, Repo: "grafana"},
		{ID: 3, Kind: events.KindDeploy, Repo: "openwebui", Status: events.StatusFailed},
		{ID: 0, Kind: events.KindDeploy, Status: events.StatusFailed}, // a system stack, unnamed
		{ID: 2, Kind: events.KindPipeline, Unit: "lab", Repo: "site", Status: events.StatusRunning},
		{ID: 1, Kind: events.KindPipeline, Unit: "lab", Repo: "site", Status: events.StatusFailed},
	}
	ids := func(es []events.Event) (out []int64) {
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	if got := ids(stillBroken(es, false)); len(got) != 2 || got[0] != 8 || got[1] != 6 {
		t.Errorf("a member: %v, want [8 6]", got)
	}
	if got := ids(stillBroken(es, true)); len(got) != 3 || got[2] != 3 {
		t.Errorf("a root admin: %v, want [8 6 3]", got)
	}
}

// The inbox lists the changes and what is broken, the header links it,
// and once the pipeline works again it is gone.
func TestTheInbox(t *testing.T) {
	s, m := server()
	s.Changes = newFakeChanges()
	ctx := context.Background()
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPipeline, Status: events.StatusFailed, Unit: "todo", Repo: "app", Commit: "c1", Title: "pipeline of todo/app failed", Key: "run:1"})
	body := get(s, "alice", "/inbox").Body.String()
	for _, want := range []string{"<title>Inbox · Garrison</title>", `data-key="c/c/todo/config/4"`, "pipeline of todo/app failed", "broken until it works again"} {
		if !strings.Contains(body, want) {
			t.Errorf("the inbox lacks %q:\n%s", want, body)
		}
	}
	if feed := get(s, "alice", "/").Body.String(); !strings.Contains(feed, `<a class="all" href="/inbox">all</a>`) || !strings.Contains(feed, "pipeline of todo/app failed") {
		t.Errorf("the feed's list of what waits lacks the broken pipeline or its link to the inbox")
	}
	m.Record(ctx, events.Event{Source: events.SourceGitea, Kind: events.KindPipeline, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: "c2", Title: "pipeline of todo/app passed", Key: "run:2"})
	if body := get(s, "alice", "/waiting?inbox=1").Body.String(); strings.Contains(body, "pipeline of todo/app failed") {
		t.Errorf("fixed, it is still listed:\n%s", body)
	}
	s.Changes = nil
	if body := get(s, "dave", "/inbox").Body.String(); !strings.Contains(body, "Nothing waits for you") {
		t.Errorf("nothing waiting, and no word of it:\n%s", body)
	}
}

// A question answered is a later event of its key: it no longer waits.
func TestAnAnsweredQuestionNoLongerWaits(t *testing.T) {
	qs := []events.Event{ // newest first
		{ID: 5, Key: "q:2~1", Status: events.StatusOK},
		{ID: 4, Key: "q:3", Status: events.StatusWaiting},
		{ID: 3, Key: "q:2", Status: events.StatusWaiting},
		{ID: 2, Key: "q:1", Status: events.StatusWaiting},
	}
	got := stillWaiting(qs, 20)
	if len(got) != 2 || got[0].ID != 4 || got[1].ID != 2 {
		t.Errorf("waiting: %+v, want 4 and 2", got)
	}
	if got := stillWaiting(qs, 1); len(got) != 1 || got[0].ID != 4 {
		t.Errorf("at most one: %+v", got)
	}
}
