package changes

import (
	"errors"
	"strings"
	"testing"
)

func TestWhatFilesAreFor(t *testing.T) {
	for _, c := range []struct{ repo, path, want string }{
		{"config", "routines.yaml", "what agents do on their own"},
		{"config", "grants.yaml", "what agents may do here"},
		{"config", "members.yaml", "who belongs here"},
		{"config", "stacks/shop.yaml", "how the app shop is deployed"},
		{"config", "restores/x.yaml", "brings an app's data back"},
		{"config", "agents/designer/prompt.md", "the agent designer"},
		{"app", ".garrison/build.yaml", "how the repo is built"},
		{"app", "docs/shots/home.png", "a picture"},
		{"app", "stacks/x.yaml", ""}, // only config's stacks deploy
		{"app", "main.go", ""},
	} {
		if got := (File{Path: c.path}).What(c.repo); !strings.Contains(got, c.want) || (c.want == "" && got != "") {
			t.Errorf("%s %s: %q, want %q", c.repo, c.path, got, c.want)
		}
	}
}

func TestWhatACardWaitsFor(t *testing.T) {
	pending := []Check{{Name: "garrison/approval", State: "pending"}}
	passed := []Check{{Name: "garrison/approval", State: "success"}}
	for _, c := range []struct {
		card  Card
		waits string
		ready bool
	}{
		{Card{Checks: pending}, "yours, if you may give it", false},
		{Card{Mine: true, Checks: pending}, "from someone who did not propose it", false},
		{Card{Mine: true, Approvals: []string{"bob"}, Checks: []Check{{State: "pending"}}}, "still running", false},
		{Card{Mine: true, Approvals: []string{"bob"}, Checks: passed}, "can be merged", true},
		{Card{Approved: true, Approvals: []string{"bob"}}, "can be merged", true},
		{Card{Mine: true, Approvals: []string{"bob"}, Checks: []Check{{State: "failure"}}}, "A check failed", false},
		{Card{Merged: true}, "It is merged", false},
		{Card{Closed: true}, "closed without merging", false},
		{Card{Mine: true, NoApproval: true, Checks: passed}, "needs no other approval here: it can be merged", true},
		{Card{Mine: true, NoApproval: true, Checks: pending}, "its checks are still running", false},
		{Card{Mine: true, NoApproval: true}, "it can be merged", true},
		// An agent's account proposed it: its person approves, as the check says.
		{Card{NoApproval: true, Checks: pending}, "yours, if you may give it", false},
	} {
		if got := c.card.Waits(); !strings.Contains(got, c.waits) {
			t.Errorf("%+v waits: %q, want %q", c.card, got, c.waits)
		}
		if c.card.Ready() != c.ready {
			t.Errorf("%+v ready: %v", c.card, !c.ready)
		}
	}
}

func TestDeploys(t *testing.T) {
	if !(Card{Repo: "config", Files: []File{{Path: "stacks/a.yaml"}}}).Deploys() || (Card{Repo: "config", Files: []File{{Path: "routines.yaml"}}}).Deploys() {
		t.Error("config: only stacks and restores deploy")
	}
	if !(Card{Repo: "app", Base: "dev"}).Deploys() || (Card{Repo: "app", Base: "feature"}).Deploys() {
		t.Error("apps: main and dev deploy")
	}
}

func TestPlain(t *testing.T) {
	for _, c := range []struct{ err, want string }{
		{"git: 409 #4 cannot be merged: it needs 1 approval(s) of admins, has 0", "needs an approval first"},
		{"git: 409 #4 cannot be merged: the check build is failure", "checks have not all passed"},
		{"git: 403 forbidden: nobody approves or rejects their own change", "someone else approves it"},
		{"git: 409 #4 cannot be merged: it conflicts with main: a.go; merge main into change/x and solve them", "conflicts with what changed"},
		{"git: 403 forbidden: you may not merge into main of todo/app", "You may not do that here"},
		{"git: 500 boom", "The Git server said: git: 500 boom"},
	} {
		if got := Plain(errors.New(c.err)); !strings.Contains(got, c.want) {
			t.Errorf("%q: %q", c.err, got)
		}
	}
}
