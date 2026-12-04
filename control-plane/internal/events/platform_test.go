package events

import (
	"strings"
	"testing"
)

// What the platform's account did for an agent is told as the agent's,
// for its person; its own work as Garrison's; a person's as theirs.
func TestThePlatformWorksForTheAgents(t *testing.T) {
	merged := func(sender, body string) []byte {
		return []byte(`{"action":"closed","repository":{"full_name":"research/news","html_url":"https://git/research/news"},"sender":{"login":"` + sender + `"},
 "pull_request":{"number":3,"title":"Add topic: AI and LLMs","body":"` + body + `","merged":true,"merge_commit_sha":"f212a8a","user":{"login":"alice"},
  "head":{"ref":"change/alice-1","sha":"h"},"base":{"ref":"main"}}}`)
	}
	note := `Adds a topic.\n\nAsked by alice through research/coder.`
	es := FromGiteaFor("admin", "pull_request", "d1", merged("admin", note))
	if len(es) != 1 || es[0].Kind != KindPRMerged || es[0].Actor != "alice" || es[0].Agent != "research/coder" ||
		es[0].Title != "research/coder merged #3 Add topic: AI and LLMs into main, for alice" {
		t.Errorf("the agents' merge: %+v", es)
	}
	if es := FromGiteaFor("admin", "pull_request", "d2", merged("carol", note)); es[0].Actor != "carol" || !strings.HasPrefix(es[0].Title, "carol merged #3") {
		t.Errorf("carol's merge: %+v", es)
	}
	if es := FromGiteaFor("admin", "pull_request", "d3", merged("admin", "No agent wrote this.")); es[0].Actor != "" || !strings.HasPrefix(es[0].Title, "Garrison merged #3") {
		t.Errorf("the platform's own merge: %+v", es)
	}
	push := []byte(`{"ref":"refs/heads/main","after":"f212a8a1","compare_url":"https://git/c","total_commits":2,"repository":{"full_name":"research/news"},"sender":{"login":"admin"},"pusher":{"login":"admin"}}`)
	if es := FromGiteaFor("admin", "push", "d4", push); len(es) != 1 || es[0].Actor != "" || !strings.HasPrefix(es[0].Title, "Garrison pushed 2 commits") {
		t.Errorf("the merge's push: %+v", es)
	}
	if es := FromGiteaFor("", "pull_request", "d5", merged("admin", note)); es[0].Actor != "admin" {
		t.Errorf("without the platform's name, as Gitea says: %+v", es)
	}
}
