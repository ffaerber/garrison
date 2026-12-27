package home

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// traceStore holds traces in memory and shows each as SeesTrace allows,
// as the database's condition does.
type traceStore []events.Trace

func (s traceStore) Traces(_ context.Context, q events.TraceQuery) ([]events.Trace, error) {
	var out []events.Trace
	for i := len(s) - 1; i >= 0; i-- {
		t := s[i]
		if q.Visibility.SeesTrace(t) && (q.Agent == "" || t.Agent == q.Agent) {
			t.Steps = nil
			out = append(out, t)
		}
	}
	return out, nil
}

func (s traceStore) Trace(_ context.Context, id int64, v events.Visibility) (events.Trace, bool, error) {
	for _, t := range s {
		if t.ID == id && v.SeesTrace(t) {
			return t, true, nil
		}
	}
	return events.Trace{}, false, nil
}

func traceServer() *Server {
	s, _ := server()
	at := time.Now().Add(-time.Minute)
	s.Traces = traceStore{
		{ID: 1, At: at, Updated: at.Add(30 * time.Second), Unit: "todo", Agent: "todo/coder", Person: "bob", Chat: "c-private", StartedBy: "person",
			Status: events.StatusOK, Task: "my private question", Calls: 1, Model: "qwen3:8b", Tokens: events.Tokens{In: 12000, Out: 345}, Steps: []events.Step{
				{Kind: events.StepThinking, Text: "reading <secret> repo"},
				{Kind: events.StepTool, Tool: "read_file", Text: `{"repo":"secret","path":"a.txt"}`},
				{Kind: events.StepResult, Tool: "read_file", Text: "the secret"},
				{Kind: events.StepSays, Text: "Done."}}},
		{ID: 2, At: at, Updated: at, Unit: "todo", Agent: "todo/designer", Person: "bob", Chat: "channel:abc", StartedBy: "person", Shared: true,
			Status: events.StatusRunning, Task: "make a short", Steps: []events.Step{{Kind: events.StepTool, Tool: "generate_media", Text: `{"style":"soft"}`}}},
		{ID: 3, At: at, Updated: at, Unit: "garrison", Agent: "garrison/operator", Person: "carol", Chat: "routine:garrison/operator/morning", StartedBy: "routine garrison/operator/morning", Shared: true,
			Status: events.StatusFailed, Task: "look at the logs", Steps: []events.Step{{Kind: events.StepError, Text: "the LLM failed"}}},
	}
	s.Access = access{
		"alice": {All: true},                              // a root admin
		"dave":  {Members: map[string]bool{"todo": true}}, // in todo
		"erin":  {},                                       // in no unit
	}
	return s
}

func TestTracesShowLikeTheAnswer(t *testing.T) {
	s := traceServer()
	sees := func(who string, id string) bool { return get(s, who, "/api/runs/"+id).Code == 200 }
	cases := []struct {
		who  string
		want map[string]bool
	}{
		{"bob", map[string]bool{"1": true, "2": true, "3": false}},    // his own, private or not
		{"dave", map[string]bool{"1": false, "2": true, "3": false}},  // todo's channel, not bob's private chat
		{"alice", map[string]bool{"1": false, "2": false, "3": true}}, // a root admin: garrison's shared only
		{"erin", map[string]bool{"1": false, "2": false, "3": false}},
	}
	for _, c := range cases {
		for id, want := range c.want {
			if got := sees(c.who, id); got != want {
				t.Errorf("%s sees run %s: %v, want %v", c.who, id, got, want)
			}
		}
	}
	// The list holds the same.
	h := s.APIHandler("https://app.garrison.home.test")
	if body := apiGet(h, "dave", "/v1/agents").Body.String(); !strings.Contains(body, "make a short") || strings.Contains(body, "my private question") || strings.Contains(body, "look at the logs") {
		t.Errorf("dave's agents:\n%s", body)
	}
	if get(s, "", "/api/runs/2").Code == 200 {
		t.Error("a run without a sign-in")
	}
}

func TestATraceShowsItsSteps(t *testing.T) {
	s := traceServer()
	var run struct {
		Task   string        `json:"task"`
		Model  string        `json:"model"`
		Tokens events.Tokens `json:"tokens"`
		Steps  []events.Step `json:"steps"`
	}
	w := get(s, "bob", "/api/runs/1")
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil || run.Task != "my private question" || run.Model != "qwen3:8b" || run.Tokens.In != 12000 ||
		len(run.Steps) != 4 || run.Steps[0].Text != "reading <secret> repo" || run.Steps[1].Tool != "read_file" {
		t.Errorf("bob's run: %v %s", err, w.Body)
	}
	if get(s, "bob", "/api/runs/x").Code != 404 || get(s, "bob", "/api/runs/99").Code != 404 {
		t.Error("a missing run is not 404")
	}
}

func TestOneAgentsTurns(t *testing.T) {
	s := traceServer()
	h := s.APIHandler("https://app.garrison.home.test")
	var groups []agentGroup
	json.Unmarshal(apiGet(h, "bob", "/v1/agents?agent=todo/coder").Body.Bytes(), &groups)
	if len(groups) != 1 || len(groups[0].Runs) != 1 || groups[0].Runs[0].Task != "my private question" {
		t.Errorf("coder's turns: %+v", groups)
	}
	s.Traces = nil
	if get(s, "bob", "/api/runs/1").Code != 404 {
		t.Error("a run without traces")
	}
}
