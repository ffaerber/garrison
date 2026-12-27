package home

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

type access map[string]events.Visibility

func (a access) Visibility(_ context.Context, who string) (events.Visibility, error) {
	if who == "newcomer" {
		return events.Visibility{}, events.ErrNoAccount
	}
	v := a[who]
	v.Person = who
	return v, nil
}

func server() (*Server, *events.Memory) {
	m := &events.Memory{}
	ctx := context.Background()
	m.Record(ctx, events.Event{Source: events.SourceDeployer, Kind: events.KindDeploy, Status: events.StatusOK, Unit: "todo", Repo: "app", Commit: "m1", Title: "deployed todo/todo@main"})
	m.Record(ctx, events.Event{Source: events.SourceGit, Kind: events.KindPush, Unit: "todo", Repo: "secret", Commit: "s1", Title: "alice pushed to secret"})
	m.Record(ctx, events.Event{Source: events.SourceGit, Kind: events.KindPRMerged, Status: events.StatusOK, Unit: "todo", Repo: "app", PR: 3, Commit: "m1", Title: "carol merged #3 <b>Our todos</b>"})
	m.Record(ctx, events.Event{Source: events.SourceGateway, Kind: "browse", Status: events.StatusRefused, Unit: "todo", Audience: events.AudienceMembers, Actor: "bob", Agent: "todo/designer", Title: "bob through todo/designer: browse was refused"})
	a := access{
		"alice": {All: true},
		"dave":  {Repos: map[string]bool{"todo/app": true, "todo/config": true}},
	}
	return &Server{Events: m, Access: a, Domain: "home.test", Now: func() time.Time { return time.Now() }}, m
}

func get(s *Server, who, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if who != "" {
		r.Header.Set(UserHeader, who)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestOnlySignedIn(t *testing.T) {
	s, _ := server()
	for _, p := range []string{"/", "/api/events", "/e/1"} {
		if w := get(s, "", p); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without a person: %d", p, w.Code)
		}
	}
	if w := get(s, "", "/healthz"); w.Code != 200 {
		t.Errorf("healthz: %d", w.Code)
	}
}

// titles is the titles of the events WHO's feed holds, with query.
func titles(t *testing.T, s *Server, who, query string) string {
	t.Helper()
	var es []events.Event
	if err := json.NewDecoder(get(s, who, "/api/events?"+query).Body).Decode(&es); err != nil {
		t.Fatalf("%s's events (%s): %v", who, query, err)
	}
	var b strings.Builder
	for _, e := range es {
		b.WriteString(e.Title + "\n")
	}
	return b.String()
}

func TestEachSeesWhatTheyMayRead(t *testing.T) {
	s, _ := server()
	all := titles(t, s, "alice", "")
	for _, want := range []string{"deployed todo/todo@main", "alice pushed to secret", "browse was refused", "carol merged #3 <b>Our todos</b>"} {
		if !strings.Contains(all, want) {
			t.Errorf("alice misses %q", want)
		}
	}
	dave := titles(t, s, "dave", "")
	if !strings.Contains(dave, "deployed todo/todo@main") || strings.Contains(dave, "pushed to secret") || strings.Contains(dave, "browse was refused") {
		t.Errorf("dave's feed:\n%s", dave)
	}
	// Bob is not in todo, but sees what he did there.
	if bob := titles(t, s, "bob", ""); !strings.Contains(bob, "browse was refused") || strings.Contains(bob, "deployed") {
		t.Errorf("bob's feed:\n%s", bob)
	}
}

func TestFilters(t *testing.T) {
	s, _ := server()
	if got := titles(t, s, "alice", "view=problems"); !strings.Contains(got, "browse was refused") || strings.Contains(got, "deployed todo") {
		t.Errorf("problems:\n%s", got)
	}
	if got := titles(t, s, "alice", "view=deploys"); !strings.Contains(got, "deployed todo") || strings.Contains(got, "merged") {
		t.Errorf("deploys:\n%s", got)
	}
	if got := titles(t, s, "alice", "q=CAROL"); !strings.Contains(got, "merged") || strings.Contains(got, "deployed todo") {
		t.Errorf("search:\n%s", got)
	}
	if got := titles(t, s, "alice", "after=4"); got != "" {
		t.Errorf("nothing new, but:\n%s", got)
	}
}

func TestAPI(t *testing.T) {
	s, _ := server()
	var es []events.Event
	if err := json.NewDecoder(get(s, "dave", "/api/events?ns=todo").Body).Decode(&es); err != nil || len(es) != 2 {
		t.Fatalf("dave's events: %v %+v", err, es)
	}
	var one struct {
		Event  events.Event   `json:"event"`
		Thread []events.Event `json:"thread"`
	}
	json.NewDecoder(get(s, "dave", "/api/events/1").Body).Decode(&one)
	if one.Event.Kind != events.KindDeploy || len(one.Thread) != 2 {
		t.Errorf("the deploy and its thread: %+v", one)
	}
	if w := get(s, "dave", "/api/events/2"); w.Code != http.StatusNotFound {
		t.Errorf("dave gets the private push: %d", w.Code)
	}
}

// The Lessons view holds what agents learnt, for whom may see each.
func TestLessonsView(t *testing.T) {
	s, m := server()
	m.Record(context.Background(), events.Event{Source: events.SourceAgents, Kind: events.KindLesson, Status: events.StatusOK, Unit: "todo", Audience: events.AudienceMembers,
		Actor: "bob", Agent: "todo/scout", Title: "todo/coder got todo/scout to finish by asking again sharper"})
	if got := titles(t, s, "alice", "view=lessons"); got != "todo/coder got todo/scout to finish by asking again sharper\n" {
		t.Errorf("the Lessons view:\n%s", got)
	}
	if got := titles(t, s, "dave", "view=lessons"); got != "" {
		t.Errorf("dave, not in todo, sees its lesson:\n%s", got)
	}
}

// Someone without an account in the Git server yet, as the first root
// admin right after the setup, waits on a page that reloads until the
// members sync has made it.
func TestTheFirstVisitWaitsForTheAccount(t *testing.T) {
	s, _ := server()
	w := get(s, "newcomer", "/models")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "is being made") || !strings.Contains(body, `http-equiv="refresh"`) ||
		!strings.Contains(body, `href="https://garrison.home.test/models"`) {
		t.Errorf("%d\n%s", w.Code, body)
	}
}

// The timeline gets the hours asked for, as each may see them, newest
// first, with just enough of each event to draw it.
func TestTheTimeline(t *testing.T) {
	s, m := server()
	old := time.Now().Add(-30 * time.Hour)
	m.Record(context.Background(), events.Event{Kind: events.KindDeploy, Unit: "todo", Repo: "app", Title: "deployed long ago", At: old})
	var got struct {
		Now    int64 `json:"now"`
		Events []mark
	}
	read := func(who, path string) {
		w := get(s, who, path)
		got.Events = nil
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v: %s", path, err, w.Body)
		}
	}
	read("alice", "/timeline")
	if len(got.Events) == 0 || got.Now == 0 {
		t.Fatalf("alice's day: %+v", got)
	}
	for i, e := range got.Events {
		if e.Title == "deployed long ago" {
			t.Error("24 hours hold an event of 30 hours ago")
		}
		if i > 0 && e.ID > got.Events[i-1].ID {
			t.Error("not newest first")
		}
		if e.At == 0 || e.Group == "" {
			t.Errorf("mark: %+v", e)
		}
	}
	read("alice", "/timeline?hours=48")
	if !slices.ContainsFunc(got.Events, func(e mark) bool { return e.Title == "deployed long ago" && e.Group == "deploy" }) {
		t.Errorf("48 hours: %+v", got.Events)
	}
	read("dave", "/timeline?hours=48")
	if slices.ContainsFunc(got.Events, func(e mark) bool { return strings.Contains(e.Title, "secret") }) {
		t.Errorf("dave sees: %+v", got.Events)
	}
	read("alice", "/timeline?view=deploys")
	for _, e := range got.Events {
		if e.Group != "deploy" {
			t.Errorf("deploys only: %+v", e)
		}
	}
}
