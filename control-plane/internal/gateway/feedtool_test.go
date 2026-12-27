package gateway

import (
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

// read_feed lists a unit's events oldest first, one per line, with whom
// each was for, the agent and a link.
func TestTheFeedForAgents(t *testing.T) {
	at := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	list := []events.Event{ // newest first, as the store gives them
		{ID: 2, At: at.Add(time.Hour), Status: "failed", Kind: "deploy", Title: "todo failed to deploy"},
		{ID: 1, At: at, Status: "ok", Kind: "pr-merged", Title: "Merged todo#4", Actor: "alice", Agent: "todo/coder", Link: "https://git.garrison.example.com/todo/app/changes/4"},
	}
	got := feedText(list, "https://example.com")
	want := "2026-12-04 08:00 ok pr-merged: Merged todo#4 (for alice, by todo/coder) https://git.garrison.example.com/todo/app/changes/4\n" +
		"2026-12-04 09:00 failed deploy: todo failed to deploy https://example.com/e/2\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := (&Tools{}).readFeed(t.Context(), Person{Name: "alice"}, "todo", 24); err == nil || !strings.Contains(err.Error(), "no feed") {
		t.Errorf("without a feed: %v", err)
	}
}
