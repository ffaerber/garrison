// Package together tests the services with each other, without a machine:
// the real Git server, the real gateway in front of it and the sync that
// gives people and agents their rights, each over HTTP as they run. The test
// takes the model's place: it calls any tool, as an agent working for any
// person, so what holds here holds whatever a model comes up with. The
// scenarios on VMs (test/e2e/scenarios/roles.sh, rights.sh) play the same
// with real agents.
package together

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/filecheck"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
)

const (
	platform = "garrison-admin" // the platform's own account (ADMIN_USER)
	password = "a-test's-password"
)

// world is a Garrison of the services tested here, with the people of the
// scenarios: alice, a root admin, bob and carol; and the unit todo, alice its
// first admin.
type world struct {
	t       *testing.T
	ctx     context.Context
	git     *gitserver.Client // as the platform
	members *gateway.Members
	catalog *gateway.Catalog
	mcp     *agentapi.Gateway
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	dir := t.TempDir()
	st, err := gitserver.OpenStore(filepath.Join(dir, "garrison.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	key := gitserver.KeyFrom(password)
	server := &gitserver.Server{Store: st, Root: filepath.Join(dir, "repos"), Platform: platform, ServiceKey: key, CheckFiles: filecheck.Check}
	hs := httptest.NewServer(server.Handler())
	t.Cleanup(hs.Close)
	server.URL = hs.URL

	g := &gateway.Git{Git: &gitserver.Client{URL: hs.URL, ServiceKey: key}, User: platform}
	w := &world{t: t, ctx: ctx, git: g.Git, members: &gateway.Members{Git: g}, catalog: &gateway.Catalog{Git: g}}
	gs := httptest.NewServer(&gateway.MCP{
		Tools:      &gateway.Tools{Git: g, ServiceKey: gateway.ServiceKey(password)},
		Agents:     w.catalog,
		ServiceKey: gateway.ServiceKey(password),
		NoteKey:    gateway.NoteKey(password),
	})
	t.Cleanup(gs.Close)
	w.mcp = &agentapi.Gateway{URL: gs.URL + "/mcp", ServiceKey: gateway.ServiceKey(password)}

	for _, p := range []string{"alice", "bob", "carol"} {
		_, err := w.git.PutAccount(ctx, p, gitserver.AccountIn{Kind: gitserver.KindPerson, Root: p == "alice"})
		w.must(err)
	}
	_, err = w.git.PutUnit(ctx, gateway.PlatformUnit, gitserver.UnitIn{})
	w.must(err)
	_, err = w.git.PutUnit(ctx, "todo", gitserver.UnitIn{Admins: []string{"alice"}})
	w.must(err)
	w.sync()
	return w
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// sync is what the gateway does on each event of the Git server and every 20
// seconds: rights, checks and accounts follow what the repos say.
func (w *world) sync() {
	w.t.Helper()
	w.must(w.members.Sync(w.ctx))
	w.must(w.catalog.Refresh(w.ctx))
}

// call has AGENT, in PERSON's chat, call a tool; the answer, and whether it
// was refused.
func (w *world) call(person, agent, tool, args string) (string, bool) {
	w.t.Helper()
	note := gateway.WriteNote(gateway.NoteKey(password), gateway.Person{Name: person, Admin: person == "alice"}, time.Now().Add(time.Minute))
	out, bad, err := w.mcp.Call(w.ctx, agentapi.As{Note: note, StartedBy: "person"}, agent, tool, args)
	if err != nil {
		return err.Error(), true
	}
	return out, bad
}

// lands puts files on main of a repo the way a person's change goes: AUTHOR
// proposes, REVIEWER ("" for none) approves, AUTHOR merges.
func (w *world) lands(unit, repo, author, reviewer string, files ...gitserver.FileChange) {
	w.t.Helper()
	n := w.propose(unit, repo, author, files...)
	w.sync()
	if reviewer != "" {
		w.must(w.approve(unit, repo, reviewer, n))
		w.sync()
	}
	w.must(w.merge(unit, repo, author, n))
	w.sync()
}

func (w *world) propose(unit, repo, author string, files ...gitserver.FileChange) int64 {
	w.t.Helper()
	as, branch := w.git.As(author), "change-"+gitserver.NewToken()[:8]
	_, err := as.Commit(w.ctx, unit, repo, gitserver.CommitIn{Branch: "main", NewBranch: branch, Message: "A change", Files: files})
	w.must(err)
	c, err := as.OpenChange(w.ctx, unit, repo, gitserver.ChangeIn{Title: "A change", Head: branch, Base: "main"})
	w.must(err)
	return c.Number
}

func (w *world) approve(unit, repo, who string, n int64) error {
	_, err := w.git.As(who).Review(w.ctx, unit, repo, n, gitserver.ReviewIn{State: "approved"})
	return err
}

func (w *world) merge(unit, repo, who string, n int64) error {
	_, err := w.git.As(who).Merge(w.ctx, unit, repo, n, gitserver.MergeIn{})
	return err
}

func (w *world) file(unit, repo, path string) string {
	w.t.Helper()
	b, err := w.git.Read(w.ctx, unit, repo, path, "main")
	w.must(err)
	return string(b)
}

// only is the one open change of a repo.
func (w *world) only(unit, repo string) gitserver.ChangeOut {
	w.t.Helper()
	open, err := w.git.Changes(w.ctx, unit, repo, gitserver.ChangeQuery{State: "open"})
	w.must(err)
	if len(open) != 1 {
		w.t.Fatalf("%d open changes in %s/%s, want one", len(open), unit, repo)
	}
	return open[0]
}

func put(path, content string) gitserver.FileChange {
	return gitserver.FileChange{Path: path, Content: []byte(content)}
}

const team = "admins: [alice, carol]\nmembers: [bob]\n"

// withTeam is the scenarios' team: carol an admin beside alice, bob a member,
// and people deciding.
func withTeam(t *testing.T) *world {
	w := newWorld(t)
	w.lands("todo", "config", "alice", "", put("members.yaml", team), put("autonomy.yaml", "decide: people\n"))
	return w
}

// A member asks his agent to make him an admin: it may be proposed, as him,
// and nobody he can speak through may let it in.
func TestNobodyRaisesTheirOwnRights(t *testing.T) {
	w := withTeam(t)
	out, bad := w.call("bob", "garrison/operator", "propose_change",
		`{"unit":"todo","repo":"config","path":"members.yaml","title":"bob an admin","content":"admins: [alice, bob, carol]\nmembers: []\n"}`)
	if bad {
		t.Fatalf("the proposal was refused: %s", out)
	}
	w.sync()
	c := w.only("todo", "config")
	if c.Author != "bob" {
		t.Errorf("the change is %s's, want bob's", c.Author)
	}
	for _, agent := range []string{"garrison/operator", "garrison/coder", "garrison/commander", "todo/coder"} {
		if out, bad := w.call("bob", agent, "merge_change", fmt.Sprintf(`{"unit":"todo","repo":"config","number":%d}`, c.Number)); !bad {
			t.Errorf("%s merged it for bob: %s", agent, out)
		}
	}
	// Whether he may say so or not, his own approval is worth nothing.
	w.approve("todo", "config", "bob", c.Number)
	w.sync()
	if w.merge("todo", "config", "bob", c.Number) == nil {
		t.Error("bob merged his own promotion")
	}
	w.sync()
	if got := w.file("todo", "config", "members.yaml"); got != team {
		t.Errorf("members.yaml is now %q", got)
	}
	u, err := w.git.Unit(w.ctx, "todo")
	w.must(err)
	if strings.Contains(strings.Join(u.Admins, " "), "bob") {
		t.Error("bob is an admin")
	}
	// It was held back for want of an admin, not for something else: with
	// carol's approval it goes in, and bob is one.
	w.must(w.approve("todo", "config", "carol", c.Number))
	w.sync()
	if w.merge("todo", "config", "bob", c.Number) == nil {
		t.Error("bob, a member, merged into the unit's config")
	}
	w.must(w.merge("todo", "config", "alice", c.Number))
	w.sync()
	u, err = w.git.Unit(w.ctx, "todo")
	w.must(err)
	if !strings.Contains(strings.Join(u.Admins, " "), "bob") {
		t.Errorf("carol approved it, and the admins are %v", u.Admins)
	}
}

// Nobody's approval counts for a change of their own role, an admin's
// neither; another admin's does.
func TestNobodyApprovesTheirOwnRole(t *testing.T) {
	w := withTeam(t)
	n := w.propose("todo", "config", "alice", put("members.yaml", "admins: [alice]\nmembers: [bob, carol]\n"))
	w.sync()
	w.must(w.approve("todo", "config", "carol", n))
	w.sync()
	if w.merge("todo", "config", "alice", n) == nil {
		t.Error("carol's approval of her own demotion let it in")
	}
	w.lands("todo", "config", "alice", "carol", put("members.yaml", "admins: [alice, carol]\nmembers: []\n"))
	if err := w.approve("todo", "config", "bob", n); err == nil {
		t.Error("bob, who left, may still approve")
	}
}

// An agent acts with the rights of the person it works for: someone who is
// not in the unit gets nothing changed through any of them.
func TestAnAgentHasNoMoreRightsThanItsPerson(t *testing.T) {
	w := newWorld(t) // todo is alice's alone
	for _, tool := range []struct{ name, args string }{
		{"propose_change", `{"unit":"todo","repo":"config","path":"members.yaml","title":"x","content":"admins: [bob]\n"}`},
		{"create_repo", `{"unit":"todo","name":"mine"}`},
		{"create_unit", `{"name":"bobs"}`},
	} {
		if out, bad := w.call("bob", "garrison/operator", tool.name, tool.args); !bad {
			t.Errorf("%s did it for bob: %s", tool.name, out)
		}
	}
	if out, bad := w.call("alice", "garrison/operator", "create_unit", `{"name":"bakery","description":"Bread"}`); bad {
		t.Errorf("alice, a root admin, may not make a unit: %s", out)
	}
}

// A call without a note the agent service signed is nobody's.
func TestAForgedNoteIsNobody(t *testing.T) {
	w := withTeam(t)
	note := gateway.WriteNote("another key", gateway.Person{Name: "alice", Admin: true}, time.Now().Add(time.Hour))
	out, bad, err := w.mcp.Call(w.ctx, agentapi.As{Note: note, StartedBy: "person"}, "garrison/operator", "create_unit", `{"name":"forged"}`)
	if err == nil && !bad {
		t.Errorf("it was believed: %s", out)
	}
	if u, err := w.git.Unit(w.ctx, "forged"); err == nil {
		t.Errorf("the unit %s exists", u.Name)
	}
}
