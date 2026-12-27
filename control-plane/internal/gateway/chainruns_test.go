package gateway

import (
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// A run's story: the lead's turn, the agent it asked and how far that one
// got, its tools, and what became of the change it opened; a summary per
// agent first.
func TestTheStoryOfARun(t *testing.T) {
	at := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)
	lead := events.Trace{ID: 10, At: at, Updated: at.Add(4 * time.Minute), Unit: "research", Agent: "research/coder", Person: "alice",
		StartedBy: "routine research/coder/upkeep-news-news", Status: events.StatusOK, Task: "Run the chain news-page. Upkeep of research/news", Calls: 4, Chain: "news-page",
		Model: "qwen3:8b", Tokens: events.Tokens{In: 20000, Out: 1000},
		Steps: []events.Step{
			{Kind: events.StepTool, Tool: "read_file"}, {Kind: events.StepTool, Tool: "read_file"},
			{Kind: events.StepTool, Tool: "ask_agent"},
			{Kind: events.StepTool, Tool: "propose_patch"},
			{Kind: events.StepResult, Text: "Opened https://git.garrison.example.com/research/news/changes/12"},
			{Kind: events.StepSays, Text: "Added 3 items."},
		}}
	scout := events.Trace{ID: 11, At: at.Add(time.Minute), Updated: at.Add(3 * time.Minute), Unit: "research", Agent: "research/scout", Person: "alice",
		StartedBy: "agent research/coder", Status: events.StatusOK, Calls: 3, Parent: 10, Chain: "news-page",
		Model: "qwen3:8b", Tokens: events.Tokens{In: 9000, Out: 1000},
		Steps: []events.Step{
			{Kind: events.StepTool, Tool: "web_search"}, {Kind: events.StepTool, Tool: "fetch"},
			{Kind: events.StepResult, Error: true, Text: "blocked"},
			{Kind: events.StepSays, Text: "Nothing new on k3s.\n\nStatus: partial: one site blocked me"},
		}}
	second := events.Trace{ID: 20, At: at.Add(time.Hour), Updated: at.Add(time.Hour + time.Minute), Unit: "research", Agent: "research/coder", Person: "alice",
		StartedBy: "routine research/coder/upkeep-news-news", Status: events.StatusFailed, Chain: "news-page"}
	changes := []events.Event{ // newest first
		{Kind: events.KindDeploy, Unit: "research", Repo: "news", Commit: "abc123", Status: events.StatusOK},
		{Kind: events.KindPipeline, Unit: "research", Repo: "news", Commit: "abc123def", Status: events.StatusOK},
		{Kind: events.KindPRMerged, Unit: "research", Repo: "news", PR: 12, Actor: "coder", Commit: "abc123def"},
		{Kind: events.KindPROpened, Unit: "research", Repo: "news", PR: 12},
	}
	got := runsText("news-page", "research", 7, []events.Run{{Turns: []events.Trace{second}}, {Turns: []events.Trace{lead, scout}}}, changes)
	for _, want := range []string{
		"2 run(s), 1 ok, 1 failed, 2m30s on average, 15.5k tokens (14.5k in, 1.0k out) a run",
		"- coder: 2 turn(s), 2m30s, 2 calls, 1 failed; 10.5k tokens (10.0k in, 500 out) a turn, 67% of the chain's; on qwen3:8b",
		"- coder: 2 turn(s)",
		"- scout: 1 turn(s), 2m0s, 3 calls, 0 failed; 10.0k tokens (9.0k in, 1.0k out) a turn, 32% of the chain's; on qwen3:8b; asked 1 time(s): 0 done, 1 partial, 0 stuck",
		"## Run 2: 2026-12-05 07:00 UTC in research, for alice, 4m0s, ok, 31.0k tokens (29.0k in, 2.0k out)",
		"- coder (first), after 0s: 4m0s, ok, 4 tool calls (read_file ×2, ask_agent, propose_patch), 21.0k tokens (20.0k in, 1.0k out) on qwen3:8b",
		"  - scout (asked by coder), after 1m0s: 2m0s, ok, 3 tool calls (fetch, web_search), 10.0k tokens (9.0k in, 1.0k out) on qwen3:8b, 1 failed; it says: partial: one site blocked me",
		"answer: Nothing new on k3s. Status: partial",
		"Change research/news#12: merged by coder; its pipeline ok; its deploy ok",
		"## Run 1: 2026-12-05 08:00 UTC in research, for alice, 1m0s, failed",
		"Changes: none opened.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func TestWhatBecameOfAChange(t *testing.T) {
	p := pr{"todo", "app", "3"}
	if s := whatBecameOf(p, nil); s != "opened, still open" {
		t.Errorf("open: %s", s)
	}
	closed := []events.Event{{Kind: events.KindPRClosed, Unit: "todo", Repo: "app", PR: 3}, {Kind: events.KindPROpened, Unit: "todo", Repo: "app", PR: 3}}
	if s := whatBecameOf(p, closed); s != "closed without a merge" {
		t.Errorf("closed: %s", s)
	}
}
