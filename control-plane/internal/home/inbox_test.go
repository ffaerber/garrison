package home

import (
	"context"
	"encoding/json"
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
		{ID: 3, Kind: events.KindDeploy, Repo: "searxng", Status: events.StatusFailed},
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

// An agent's image that failed is broken until that agent's is built, also
// with other packages; a build of the repo or of another agent's is not it.
func TestAnAgentsImageIsBrokenUntilItIsBuilt(t *testing.T) {
	image := func(id int64, agent, sum, status string) events.Event {
		return events.Event{ID: id, Kind: events.KindPipeline, Unit: "garrison", Repo: "config", Agent: agent, Status: status, Key: events.AgentImage + agent + ":" + sum}
	}
	failed := image(1, "designer", "a", events.StatusFailed)
	repo := events.Event{ID: 2, Kind: events.KindPipeline, Unit: "garrison", Repo: "config", Status: events.StatusOK}
	if got := stillBroken([]events.Event{image(3, "scout", "b", events.StatusOK), repo, failed}, true); len(got) != 1 || got[0].ID != 1 {
		t.Errorf("still to be built: %+v", got)
	}
	if got := stillBroken([]events.Event{image(4, "designer", "c", events.StatusOK), failed}, true); len(got) != 0 {
		t.Errorf("built since: %+v", got)
	}
}

// The inbox lists the changes and what is broken, and once the pipeline
// works again it is gone.
func TestTheInbox(t *testing.T) {
	s, m := server()
	s.Changes = newFakeChanges()
	h := s.APIHandler("https://app.garrison.home.test")
	ctx := context.Background()
	inbox := func(who string) inboxJSON {
		var in inboxJSON
		if err := json.Unmarshal(apiGet(h, who, "/v1/inbox").Body.Bytes(), &in); err != nil {
			t.Fatalf("%s's inbox: %v", who, err)
		}
		return in
	}
	m.Record(ctx, events.Event{Source: events.SourceGit, Kind: events.KindPipeline, Status: events.StatusFailed, Unit: "todo", Repo: "app", Commit: "c1", Title: "pipeline of todo/app failed", Key: "run:1"})
	if in := inbox("alice"); len(in.Changes) != 1 || len(in.Broken) != 1 || in.Broken[0].Title != "pipeline of todo/app failed" {
		t.Errorf("alice's inbox: %+v", in)
	}
	m.Record(ctx, events.Event{Source: events.SourceGit, Kind: events.KindPipeline, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: "c2", Title: "pipeline of todo/app passed", Key: "run:2"})
	if in := inbox("alice"); len(in.Broken) != 0 {
		t.Errorf("fixed, it is still listed: %+v", in.Broken)
	}
	s.Changes = nil
	if in := inbox("dave"); len(in.Changes)+len(in.Broken)+len(in.Questions) != 0 {
		t.Errorf("nothing waits for dave, but: %+v", in)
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
