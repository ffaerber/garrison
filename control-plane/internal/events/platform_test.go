package events

import (
	"strings"
	"testing"

	"garrison/control-plane/internal/gitserver"
)

// What the platform's account did for an agent is told as the agent's,
// for its person; its own work as Garrison's; a person's as theirs.
func TestThePlatformWorksForTheAgents(t *testing.T) {
	merged := func(id int64, actor, body string) gitserver.Event {
		return gitserver.Event{ID: id, Kind: gitserver.EvChangeMerged, Unit: "research", Repo: "news", Actor: actor, Change: 3,
			Title: "Add topic: AI and LLMs", Body: body, Head: "change/alice-1", Base: "main", After: "f212a8a"}
	}
	note := "Adds a topic.\n\nAsked by alice through research/coder."
	es := FromGitFor("admin", merged(1, "admin", note))
	if len(es) != 1 || es[0].Kind != KindPRMerged || es[0].Actor != "alice" || es[0].Agent != "research/coder" ||
		es[0].Title != "research/coder merged #3 Add topic: AI and LLMs into main, for alice" {
		t.Errorf("the agents' merge: %+v", es)
	}
	if es := FromGitFor("admin", merged(2, "carol", note)); es[0].Actor != "carol" || !strings.HasPrefix(es[0].Title, "carol merged #3") {
		t.Errorf("carol's merge: %+v", es)
	}
	if es := FromGitFor("admin", merged(3, "admin", "No agent wrote this.")); es[0].Actor != "" || !strings.HasPrefix(es[0].Title, "Garrison merged #3") {
		t.Errorf("the platform's own merge: %+v", es)
	}
	push := gitserver.Event{ID: 4, Kind: gitserver.EvPush, Unit: "research", Repo: "news", Actor: "admin", Branch: "main", After: "f212a8a1", Commits: []string{"a", "b"}}
	if es := FromGitFor("admin", push); len(es) != 1 || es[0].Actor != "" || !strings.HasPrefix(es[0].Title, "Garrison pushed 2 commits") {
		t.Errorf("the merge's push: %+v", es)
	}
	if es := FromGitFor("", merged(5, "admin", note)); es[0].Actor != "admin" {
		t.Errorf("without the platform's name, as the Git server says: %+v", es)
	}
}
