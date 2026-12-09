package agentapi

import (
	"testing"
)

// The steps an agent offered are the chat's follow-ups, until its next turn.
func TestNextStepsAreTheChatsFollowUps(t *testing.T) {
	var n nextSteps
	text := "Next step: Have @coder fix the background colour of todo/app\nNext step: Show me a screenshot of the todo app\nThese show as buttons."
	var steps []string
	for _, m := range nextStep.FindAllStringSubmatch(text, -1) {
		steps = append(steps, m[1])
	}
	n.set("c1", steps)
	if got := n.get("c1"); len(got) != 2 || got[0] != "Have @coder fix the background colour of todo/app" {
		t.Fatalf("%q", got)
	}
	if n.get("c2") != nil || n.get("") != nil {
		t.Error("another chat's")
	}
	n.set("c1", nil)
	if n.get("c1") != nil {
		t.Error("kept after a turn without")
	}
}
