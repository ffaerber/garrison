package home

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
)

// fakeChanges: todo/config#4, alice's routine, waits for an approval; bob
// is todo's other admin, dave may not read it.
type fakeChanges struct {
	building bool
	auto     string
	card     changes.Card
	approved []string
	merged   bool
	// checking: merges refused for running checks, after an approval
	checking int
}

func newFakeChanges() *fakeChanges {
	return &fakeChanges{card: changes.Card{Unit: "todo", Repo: "config", Number: 4, Title: "A screenshot every morning",
		Body: "Asked by alice through todo/operator.", Author: "alice", Base: "main", URL: "https://git.garrison.home.test/todo/config/pulls/4",
		Files:  []changes.File{{Path: "routines.yaml", Status: "modified"}, {Path: "grants.yaml", Status: "modified"}},
		Checks: []changes.Check{{Name: "garrison/approval", State: "pending", Detail: "waits for an admin of todo who did not write it"}}}}
}

func (f *fakeChanges) Card(_ context.Context, person, ns, repo string, n int) (changes.Card, error) {
	if person == "dave" {
		return changes.Card{}, changes.ErrForbidden
	}
	if ns != "todo" || repo != "config" || n != 4 {
		return changes.Card{}, errors.New("git: 404 change x/app#9: not found")
	}
	c := f.card
	c.Approvals = f.approved
	c.Merged = f.merged
	c.Mine = person == c.Author
	for _, a := range f.approved {
		c.Approved = c.Approved || a == person
	}
	if len(f.approved) > 0 {
		c.Checks = []changes.Check{{Name: "garrison/approval", State: "success"}}
	}
	return c, nil
}

func (f *fakeChanges) Waiting(ctx context.Context, person string, limit int) ([]changes.Card, error) {
	if person != "bob" && person != "alice" {
		return nil, nil
	}
	c, err := f.Card(ctx, person, "todo", "config", 4)
	return []changes.Card{c}, err
}

func (f *fakeChanges) Approve(_ context.Context, person, ns, repo string, n int) error {
	if person == "alice" {
		return errors.New("git: 403 forbidden: nobody approves or rejects their own change")
	}
	f.approved = append(f.approved, person)
	return nil
}

func (f *fakeChanges) Diff(_ context.Context, person, ns, repo string, n int) (string, error) {
	if person == "dave" {
		return "", changes.ErrForbidden
	}
	if ns != "todo" || repo != "config" || n != 4 {
		return "", errors.New("git: 404 change x/app#9: not found")
	}
	return "diff --git a/routines.yaml b/routines.yaml\n--- a/routines.yaml\n+++ b/routines.yaml\n@@ -1,1 +1,2 @@\n routines:\n+  - name: screenshot\n", nil
}

func (f *fakeChanges) Merge(_ context.Context, person, ns, repo string, n int) error {
	if len(f.approved) == 0 {
		return errors.New("git: 409 #4 cannot be merged: it needs 1 approval(s) of admins, has 0")
	}
	if f.checking > 0 {
		f.checking--
		return errors.New("git: 409 #4 cannot be merged: the check garrison/approval is pending")
	}
	if f.building {
		return errors.New("git: 409 #4 cannot be merged: " + gitserver.NotEnded)
	}
	f.merged = true
	return nil
}

func (f *fakeChanges) WhenGreen(_ context.Context, person, ns, repo string, n int, on bool) error {
	f.auto = ""
	if on {
		f.auto = person
	}
	return nil
}

// A merge during the build is one for when it passed, and can be taken back.
func TestAMergeDuringTheBuildWaitsForIt(t *testing.T) {
	s, m := server()
	f := newFakeChanges()
	f.approved, f.building = []string{"bob"}, true
	s.Changes = f
	h := s.APIHandler("https://app.garrison.home.test")
	act := func(action string) *httptest.ResponseRecorder {
		return apiDo(h, "POST", "alice", "/v1/changes/todo/config/4/"+action, "Origin", "https://app.garrison.home.test")
	}
	if w := act("merge"); w.Code != 200 || f.merged || f.auto != "alice" {
		t.Fatalf("%d merged=%v auto=%q %s", w.Code, f.merged, f.auto, w.Body.String())
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Limit: 50})
	if len(es) == 0 || es[0].Title != "alice has todo/config#4 merged once its build passed" {
		t.Errorf("the feed: %+v", es)
	}
	if w := act("hold"); w.Code != 200 || f.auto != "" {
		t.Errorf("held: %d %q", w.Code, f.auto)
	}
}

// Each person's inbox holds the changes waiting for them, or theirs.
func TestTheChangesThatWait(t *testing.T) {
	s, _ := server()
	s.Changes = newFakeChanges()
	h := s.APIHandler("https://app.garrison.home.test")
	for who, want := range map[string]int{"bob": 1, "alice": 1, "carol": 0} {
		var in inboxJSON
		if err := json.Unmarshal(apiGet(h, who, "/v1/inbox").Body.Bytes(), &in); err != nil || len(in.Changes) != want {
			t.Errorf("%s's inbox: %v %+v", who, err, in.Changes)
		}
	}
	// Who may not read it, or asks for one that is not there, finds nothing.
	for _, c := range []struct{ who, path string }{{"dave", "/v1/changes/todo/config/4"}, {"bob", "/v1/changes/todo/config/9"}, {"bob", "/v1/changes/todo/config/x"}} {
		if w := apiGet(h, c.who, c.path); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: status %d, want 404", c.who, c.path, w.Code)
		}
	}
}

// A merge waits for an approval, and says so in plain words; each step is
// in the feed.
func TestAMergeWaitsForAnApproval(t *testing.T) {
	s, m := server()
	f := newFakeChanges()
	s.Changes = f
	h := s.APIHandler("https://app.garrison.home.test")
	act := func(who, action string) *httptest.ResponseRecorder {
		return apiDo(h, "POST", who, "/v1/changes/todo/config/4/"+action, "Origin", "https://app.garrison.home.test")
	}
	if w := act("alice", "merge"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "It needs an approval first") || f.merged {
		t.Fatalf("an early merge: %d merged=%v %s", w.Code, f.merged, w.Body.String())
	}
	if w := act("alice", "approve"); !strings.Contains(w.Body.String(), "someone else approves it") {
		t.Errorf("alice approving her own: %d %s", w.Code, w.Body.String())
	}
	if w := act("bob", "approve"); w.Code != 200 || len(f.approved) != 1 {
		t.Fatalf("bob approving: %d %v", w.Code, f.approved)
	}
	if w := act("alice", "merge"); w.Code != 200 || !f.merged {
		t.Fatalf("alice merging: %d %s", w.Code, w.Body.String())
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Limit: 50})
	var said []string
	for _, e := range es {
		if e.Source == events.SourceHome {
			said = append(said, e.Title)
		}
	}
	if strings.Join(said, "|") != "alice merged todo/config#4 in the app|bob approved todo/config#4 in the app" {
		t.Errorf("the feed has %q", said)
	}
}

// Approve and merge waits a moment for the checks the approval starts; if
// they never pass, it is approved and says what still waits.
func TestApproveAndMergeWaitsForTheChecks(t *testing.T) {
	s, _ := server()
	s.MergeWait = 50 * time.Millisecond
	f := newFakeChanges()
	f.checking = 2 // the approval check takes a moment
	s.Changes = f
	h := s.APIHandler("https://app.garrison.home.test")
	if w := apiDo(h, "POST", "bob", "/v1/changes/todo/config/4/approve-and-merge", "Origin", "https://app.garrison.home.test"); w.Code != 200 || !f.merged || len(f.approved) != 1 {
		t.Fatalf("approve and merge: %d merged=%v approved=%v", w.Code, f.merged, f.approved)
	}
	f = newFakeChanges()
	f.checking = 1000
	s.Changes = f
	w := apiDo(h, "POST", "bob", "/v1/changes/todo/config/4/approve-and-merge", "Origin", "https://app.garrison.home.test")
	if body := w.Body.String(); w.Code != http.StatusConflict || f.merged || len(f.approved) != 1 ||
		!strings.Contains(body, "approved, not merged yet") || !strings.Contains(body, "checks have not all passed") {
		t.Errorf("checks not passing: %d merged=%v %s", w.Code, f.merged, body)
	}
}
