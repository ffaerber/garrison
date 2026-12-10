package agentapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestTurnProblems(t *testing.T) {
	for _, c := range []struct {
		end  turnEnd
		want []string
	}{
		{turnEnd{Answer: "todo runs, and is healthy."}, nil},
		{turnEnd{Answer: "  \n"}, []string{ProblemNoAnswer}},
		{turnEnd{Answer: "I made the repo.\n\nLet me check its README now."}, []string{ProblemAnnounced}},
		{turnEnd{Answer: "Now I'll propose the stack file:"}, []string{ProblemAnnounced}},
		{turnEnd{Answer: "Okay, I will look at the logs…"}, []string{ProblemAnnounced}},
		// A promise to the person, or a question, is no announcement.
		{turnEnd{Answer: "Proposed: https://x/c/todo/config/1\n\nI'll tell you when it is merged."}, nil},
		{turnEnd{Answer: "Let me know: member or admin?"}, nil},
		{turnEnd{Answer: "It is proposed.\n\nLet me know if you want another name."}, nil},
		{turnEnd{Answer: "Could not reach the repo.\n\nStatus: stuck: no access"}, []string{ProblemStuck}},
		{turnEnd{Answer: "Done.\n\nStatus: done"}, nil},
		{turnEnd{Looped: true, Err: errors.New("x")}, []string{ProblemLoop}},
		{turnEnd{Capped: true, Err: errors.New("x")}, []string{ProblemToolCap}},
		{turnEnd{Ctx: context.DeadlineExceeded, Err: context.DeadlineExceeded}, []string{ProblemTimeout}},
		{turnEnd{Err: fmt.Errorf("pi: %w", context.Canceled)}, nil},
		{turnEnd{Err: errors.New("502 llm")}, []string{ProblemError}},
	} {
		if got := c.end.problems(); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.end, got, c.want)
		}
	}
}

func TestTurnMetricsText(t *testing.T) {
	var m turnMetrics
	if got := m.text(); strings.Contains(got, "} ") {
		t.Errorf("no turns yet, but samples: %s", got)
	}
	m.count("garrison/operator", "basalt/qwen", nil)
	m.count("garrison/operator", "basalt/qwen", []string{ProblemAnnounced})
	got := m.text()
	for _, want := range []string{
		`garrison_agent_turns_total{agent="garrison/operator",model="basalt/qwen"} 2`,
		`garrison_agent_turn_problems_total{agent="garrison/operator",model="basalt/qwen",problem="announced"} 1`,
		`garrison_agent_turn_problems_total{agent="garrison/operator",model="basalt/qwen",problem="loop"} 0`,
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
}
