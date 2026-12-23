package agentapi

import (
	"context"
	"testing"
	"unicode/utf8"

	"garrison/control-plane/internal/sandbox"
)

// A turn that used up its tool calls stops once the last one is done: cut
// off in the middle, it left a merge half asked for.
func TestTheLastToolCallIsDone(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	h := &harness{out: &collect{}, run: sandbox.Run{Repeats: &sandbox.Repeats{}}, max: 3, stop: stop}
	start, end := sandbox.Event{Type: "tool_execution_start", ToolName: "bash"}, sandbox.Event{Type: "tool_execution_end", ToolName: "bash"}
	h.on(start)
	h.on(end)
	h.on(start) // two at once, the last allowed
	h.on(start)
	if ctx.Err() != nil {
		t.Fatal("stopped while its last calls ran")
	}
	h.on(end)
	if ctx.Err() != nil {
		t.Fatal("stopped while one still ran")
	}
	h.on(end)
	if ctx.Err() == nil || !h.capped {
		t.Error("goes on past its limit")
	}
}

// What the steps show of a call is cut between characters: half a "…" in
// them made Postgres refuse the turn's whole answer.
func TestStepsAreCutBetweenCharacters(t *testing.T) {
	for n := range 12 {
		if got := shorten("a…b…c…d", n); !utf8.ValidString(got) {
			t.Errorf("shorten to %d: %q", n, got)
		}
	}
}
