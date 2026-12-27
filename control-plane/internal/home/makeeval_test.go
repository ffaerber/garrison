package home

import (
	"context"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/evals"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
)

// proposals records what is proposed, with config files as on main.
type proposals struct {
	files    map[string]string // org/path
	proposed []string          // as org/path: content
}

func (p *proposals) File(_ context.Context, org, _, path string) (string, error) {
	return p.files[org+"/"+path], nil
}
func (p *proposals) ProposeAs(_ context.Context, as, org, _ string, files map[string]string, title, _, branch, _ string) (gateway.Change, error) {
	for path, content := range files {
		p.proposed = append(p.proposed, as+" "+org+"/"+path+" "+branch+": "+content)
	}
	return gateway.Change{Unit: org, Repo: "config", Number: 4, Title: title}, nil
}

// TestMakeThisAnEval: bob makes his turn with todo's coder a case, with the
// turn before it in the chat; it is proposed to todo's own evals.yaml, as
// bob. A garrison turn's goes to the agent's file in garrison/config; a
// turn one cannot see, or one still running, is none.
func TestMakeThisAnEval(t *testing.T) {
	s := traceServer()
	at := time.Now()
	s.Traces = append(s.Traces.(traceStore),
		events.Trace{ID: 4, At: at, Unit: "todo", Agent: "todo/coder", Person: "bob", Chat: "c-private", Status: events.StatusOK,
			Task: "and make it blue", Steps: []events.Step{
				{Kind: events.StepTool, Tool: "propose_change", Text: `{"repo":"app","path":"style.css"}`},
				{Kind: events.StepResult, Tool: "propose_change", Text: "Opened change todo/app#2."},
				{Kind: events.StepSays, Text: "Proposed: todo/app#2."}}})
	p := &proposals{files: map[string]string{"todo/evals.yaml": "runs: 2\n"}}
	s.Evals = p
	h := s.APIHandler("https://app.garrison.home.test")

	w := apiSend(h, "POST", "bob", "/v1/runs/4/eval", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"number":4`) || len(p.proposed) != 1 {
		t.Fatalf("%d %s %q", w.Code, w.Body, p.proposed)
	}
	head, file, _ := strings.Cut(p.proposed[0], ": ")
	if head != "bob todo/evals.yaml change/eval-4" {
		t.Errorf("proposed %q", head)
	}
	cases, err := evals.ParseUnit([]byte(file), "todo")
	if err != nil || len(cases) != 1 || cases[0].Say != "and make it blue" || len(cases[0].History) != 1 ||
		cases[0].History[0].Person != "my private question" || cases[0].History[0].Agent != "Done." ||
		len(cases[0].Expect.Calls) != 1 || cases[0].Expect.Calls[0] != "propose_change" || !strings.Contains(file, "runs: 2") {
		t.Errorf("%v %+v\n%s", err, cases, file)
	}

	// garrison's turn, by a root admin: the agent's own file.
	s.Traces = append(s.Traces.(traceStore), events.Trace{ID: 5, Unit: "garrison", Agent: "garrison/operator", Person: "carol", Chat: "routine:x", Shared: true,
		Status: events.StatusOK, Task: "look at the logs", Steps: []events.Step{{Kind: events.StepSays, Text: "All is well."}}})
	if w := apiSend(h, "POST", "alice", "/v1/runs/5/eval", ""); w.Code != 200 || !strings.HasPrefix(p.proposed[1], "alice garrison/agents/operator/evals.yaml ") {
		t.Errorf("garrison's: %d %s %q", w.Code, w.Body, p.proposed)
	}
	// Not seen: as if not there. Still running: not yet.
	if w := apiSend(h, "POST", "erin", "/v1/runs/4/eval", ""); w.Code != 404 {
		t.Errorf("erin: %d", w.Code)
	}
	if w := apiSend(h, "POST", "bob", "/v1/runs/2/eval", ""); w.Code != 409 || len(p.proposed) != 2 {
		t.Errorf("running: %d %q", w.Code, p.proposed)
	}
}
