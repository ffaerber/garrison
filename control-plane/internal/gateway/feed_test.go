package gateway

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
)

func TestToolEvents(t *testing.T) {
	dev := &agents.Agent{Unit: "todo", Name: "developer"}
	bob := Person{Name: "bob", StartedBy: "person"}
	args := json.RawMessage(`{"unit":"todo","repo":"app"}`)

	if _, ok := toolEvent(bob, dev, "read_file", args, "contents", nil); ok {
		t.Error("a read went to the feed")
	}
	e, ok := toolEvent(bob, dev, "propose_patch", args, "Proposed: https://git.garrison.home.test/todo/app/changes/5 (branch change/bob-1)", nil)
	if !ok || e.Status != events.StatusOK || e.PR != 5 || e.Link != "https://git.garrison.home.test/todo/app/changes/5" ||
		e.Agent != "todo/developer" || e.Actor != "bob" || e.Audience != events.AudienceMembers || e.Title != "bob through todo/developer: propose patch on todo/app #5" {
		t.Errorf("propose: %+v", e)
	}
	e, ok = toolEvent(bob, dev, "browse", json.RawMessage(`{"url":"https://example.org/"}`), "", refused{"only the installation's own pages"})
	if !ok || e.Status != events.StatusRefused || e.Unit != "todo" || !strings.Contains(e.Title, "browse was refused") || !strings.Contains(e.Title, "example.org") {
		t.Errorf("refusal: %+v", e)
	}
	e, _ = toolEvent(bob, dev, "merge_change", json.RawMessage(`{"unit":"todo","repo":"app","number":5}`), "", errors.New("the Git server is down"))
	if e.Status != events.StatusFailed || e.PR != 5 {
		t.Errorf("failure: %+v", e)
	}
	routine := Person{Name: "agent-todo-developer", Unattended: true, Owner: "bob", StartedBy: "routine todo/developer/nightly"}
	e, _ = toolEvent(routine, dev, "propose_patch", args, "https://git.garrison.home.test/todo/app/changes/6", nil)
	if e.Actor != "bob" || e.StartedBy != "routine todo/developer/nightly" || !strings.HasSuffix(e.Title, "with nobody watching") {
		t.Errorf("routine: %+v", e)
	}
}

// A change is found by the Git server's link or the app's; a build's link
// is no change.
func TestChangeLinks(t *testing.T) {
	for text, want := range map[string]string{
		"Proposed: https://git.garrison.home.test/todo/app/changes/5 (branch x)": "5",
		"See https://app.garrison.home.test/c/todo/app/7.":                       "7",
		"Built: https://app.garrison.home.test/b/todo/app/9":                     "",
		"https://git.garrison.home.test/todo/app/builds/3":                       "",
	} {
		got := ""
		if m := pullLink.FindStringSubmatch(text); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
		m := prLink.FindStringSubmatch(text)
		if (m != nil) != (want != "") || (m != nil && (m[1]+m[3] != "todo" || m[2]+m[4] != "app" || m[5] != want)) {
			t.Errorf("prLink in %q: %q", text, m)
		}
	}
}
