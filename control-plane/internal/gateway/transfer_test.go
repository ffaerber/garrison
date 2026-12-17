package gateway

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
)

// transferGit has what the checks of a transfer read: research's config
// at h, the change's head, the units and repos, and lab's members.yaml.
func transferGit(t *testing.T, transfer string) *Gitea {
	env, g := newGit(t)
	env.Repo("research", "config", map[string]string{"members.yaml": "admins: [alice, bob]\n"})
	env.Write("research", "config", "h", "Transfer", map[string]string{
		"transfers/fd.yaml": transfer,
		"routines.yaml":     "- name: fd-news\n  chain: news-page\n  every: 24h\n",
		"secrets/fd.yaml":   "sops: {}\n",
	})
	env.Repo("research", "fd", nil)
	env.Repo("lab", "config", map[string]string{"members.yaml": "admins: [carol]\nmembers: [dave]\n"})
	env.Repo("lab", "taken", nil)
	return g
}

func TestTransferProblems(t *testing.T) {
	ctx := context.Background()
	fd, err := stack.ParseIn([]byte("source: fd\nentrypoint: web\nservices:\n  web: { image: \"x:1\", port: 8080 }\nenvironments:\n  main: {}\n"), "research", "fd")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := stack.ParseIn([]byte("source: other\nentrypoint: web\nservices:\n  web: { image: \"x:1\", port: 8080 }\nenvironments:\n  main: {}\n"), "research", "other")
	stacks := map[string]*stack.Stack{"fd": fd, "other": other}
	for transfer, want := range map[string]string{
		"repo: fd\nstack: fd\nto: lab\nroutines: [fd-news]\nsecrets: [fd]\n": "",
		"repo: fd\nstack: fd\nto: nowhere\n":                                 "there is no unit nowhere",
		"repo: fd\nstack: other\nto: lab\n":                                  "deploys the repo other",
		"repo: taken\nto: lab\n":                                             "there is no repo research/taken; transfers/fd.yaml: lab has a repo taken already",
		"repo: fd\nto: lab\nroutines: [daily]\n":                             "has no routine daily",
		"repo: fd\nto: lab\nsecrets: [gone]\n":                               "research has no secret gone",
	} {
		g := transferGit(t, transfer)
		out, err := g.transferProblems(ctx, configFiles{g: g, ns: "research", ref: "h"}, "research", stacks)
		got := strings.Join(out, "; ")
		if err != nil || (want == "" && got != "") || (want != "" && !strings.Contains(got, want)) {
			t.Errorf("%q: %v %q", transfer, err, got)
		}
	}
}

// Both units approve: an admin of the one it goes to too, or a root admin.
func TestTransferApproval(t *testing.T) {
	ctx := context.Background()
	g := transferGit(t, "repo: fd\nto: lab\n")
	for _, c := range []struct {
		authors, approvers []string
		ok                 bool
	}{
		{[]string{"alice"}, []string{"bob"}, false},          // research's admin alone
		{[]string{"alice"}, []string{"bob", "carol"}, true},  // and lab's
		{[]string{"alice"}, []string{"bob", "dave"}, false},  // lab's member is no admin
		{[]string{"carol"}, []string{"bob", "carol"}, false}, // lab's admin wrote it
		{[]string{"alice"}, []string{"bob", "root"}, true},   // a root admin counts for both
	} {
		ok, why, err := g.transferApproval(ctx, "research", "h", c.authors, c.approvers, []string{"root"})
		if err != nil || ok != c.ok || (!ok && !strings.Contains(why, "an admin of lab")) {
			t.Errorf("%v approved by %v: %v %q %v", c.authors, c.approvers, ok, why, err)
		}
	}
}
