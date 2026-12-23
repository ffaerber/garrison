package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
)

// grantsGit is homepage with todo (branches main and dev) and the private
// secret: alice is an admin, bob and agent-smith, a person, members; carol
// is not in homepage; the agent dev's account may write to todo. garrison's
// agent dev gets a grant from homepage.
func grantsGit(t *testing.T) (*gittest.Env, *Tools) {
	t.Helper()
	env, g := newGit(t)
	ctx := context.Background()
	env.Person("carol", false)
	env.Unit("homepage", []string{"alice"}, []string{"bob", "agent-smith"})
	env.Repo("garrison", "config", map[string]string{"agents/dev/agent.yaml": "tools: [propose_patch, merge_change]\n", "agents/dev/prompt.md": "Code.\n"})
	env.Repo("homepage", "config", map[string]string{"members.yaml": "admins: [alice]\nmembers: [bob, agent-smith]\n",
		"grants.yaml": "- {agent: dev, repo: todo, level: propose, for: everyone}\n"})
	env.Repo("homepage", "todo", map[string]string{"README.md": "todo\n"})
	env.Write("homepage", "todo", "dev", "Dev", map[string]string{"dev.md": "dev\n"})
	env.Repo("homepage", "secret", map[string]string{"README.md": "secret\n"})
	private := true
	if _, err := env.Git.PutRepo(ctx, "homepage", "secret", gitserver.RepoIn{Private: &private}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Git.PutAccount(ctx, "agent-homepage-dev", gitserver.AccountIn{Kind: gitserver.KindAgent}); err != nil {
		t.Fatal(err)
	}
	access := map[string]gitserver.Level{"agent-homepage-dev": gitserver.Write}
	if _, err := env.Git.PutRepo(ctx, "homepage", "todo", gitserver.RepoIn{Access: &access}); err != nil {
		t.Fatal(err)
	}
	return env, &Tools{Git: g}
}

// patches are new files, one per call, so that each applies.
var patches atomic.Int64

func aPatch() string { return newFile(fmt.Sprintf("f%d", patches.Add(1)), "x") }

// newest is the newest change of homepage/todo.
func newest(env *gittest.Env) *gitserver.ChangeOut { return newestOf(env, "homepage", "todo") }

// pass sets the check ci on change n's head.
func pass(t *testing.T, env *gittest.Env, n int64, state string) {
	t.Helper()
	if err := env.Git.SetCheck(context.Background(), "homepage", "todo", env.Get("homepage", "todo", n).HeadSHA, gitserver.CheckIn{Context: "ci", State: state}); err != nil {
		t.Fatal(err)
	}
}

// A change to a unit's repo goes with that unit's grants, also
// when the person asked the agent elsewhere, e.g. in a private chat.
func TestAChangeUsesTheGrantsOfItsUnit(t *testing.T) {
	env, tools := grantsGit(t)
	carol := Person{Name: "carol", StartedBy: "person"}
	raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "patch": aPatch(), "title": "T", "base": "dev"})
	dev := &agents.Agent{Unit: "garrison", Name: "dev", Tools: []string{"propose_patch"}}
	out, err := tools.Call(context.Background(), carol, dev, "propose_patch", raw)
	if err != nil || !strings.Contains(out, "Branch: agent/dev/carol-") || !strings.Contains(out, "agent-homepage-dev") {
		t.Fatalf("carol through garrison's dev: %q %v", out, err)
	}
	if ch := newest(env); ch.Author != "agent-homepage-dev" || !strings.Contains(ch.Body, "Asked by carol (not in homepage) through homepage/dev.") {
		t.Errorf("%s: %q", ch.Author, ch.Body)
	}
	// A run without a person keeps to its own unit's grants.
	if _, err := tools.Call(context.Background(), Person{Name: "agent-garrison-dev", Unattended: true, Owner: "carol"}, dev, "propose_patch", raw); err == nil || !strings.Contains(err.Error(), "no grant with unattended") {
		t.Errorf("unattended: %v", err)
	}
}

func TestGrants(t *testing.T) {
	env, tools := grantsGit(t)
	dev := &agents.Agent{Unit: "homepage", Name: "dev", Tools: []string{"propose_patch", "merge_change"}, Grants: []agents.Grant{
		{Repo: "todo", Level: agents.LevelPropose, For: agents.ForEveryone},
		{Repo: "todo", Branch: "dev", Level: agents.LevelAutonomous, For: agents.ForMembers},
		{Repo: "todo", Branch: "main", Level: agents.LevelAutonomous, For: agents.ForAdmins, Checks: []string{"ci"}},
	}}
	ctx := context.Background()
	alice, bob, carol := Person{Name: "alice", StartedBy: "person"}, Person{Name: "bob", StartedBy: "person"}, Person{Name: "carol", StartedBy: "person"}
	propose := func(p Person, a *agents.Agent, base, branch string) (string, error) {
		raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "patch": aPatch(), "title": "T", "base": base, "branch": branch})
		return tools.Call(ctx, p, a, "propose_patch", raw)
	}
	merge := func(p Person, n int64) (string, error) {
		raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "number": n})
		return tools.Call(ctx, p, dev, "merge_change", raw)
	}

	// bob may write himself: his proposal is his.
	if out, err := propose(bob, dev, "dev", ""); err != nil || !strings.Contains(out, "Branch: change/bob-") || newest(env).Author != "bob" {
		t.Fatalf("bob: %q %v", out, err)
	}
	// carol may not, but dev may propose for everyone: by its account.
	out, err := propose(carol, dev, "dev", "")
	if err != nil || !strings.Contains(out, "Branch: agent/dev/carol-") || !strings.Contains(out, "agent-homepage-dev") {
		t.Fatalf("carol: %q %v", out, err)
	}
	carols := newest(env)
	if carols.Author != "agent-homepage-dev" || !strings.Contains(carols.Body, "Asked by carol (not in homepage) through homepage/dev.") {
		t.Errorf("carol's: %s %q", carols.Author, carols.Body)
	}
	// Without that grant, carol gets nothing.
	other := &agents.Agent{Unit: "homepage", Name: "other", Tools: []string{"propose_patch"}}
	if _, err := propose(carol, other, "dev", ""); err == nil || !strings.Contains(err.Error(), "has no grant") {
		t.Errorf("carol through other: %v", err)
	}
	// Adding to carol's change, as bob, notes him.
	if _, err := propose(bob, dev, "dev", carols.Head); err != nil {
		t.Fatal(err)
	}
	if cs := env.Get("homepage", "todo", carols.Number).Comments; len(cs) != 1 || !strings.HasPrefix(cs[0].Body, "Changes added, asked by bob through homepage/dev.") {
		t.Errorf("comments: %+v", cs)
	}

	// Merging carol's work into dev: carol never merges; bob may by the
	// grant, but it holds carol's work, so someone who did not ask must
	// approve it first.
	if _, err := merge(carol, carols.Number); err == nil || !strings.Contains(err.Error(), "no grant to merge") {
		t.Errorf("carol merged: %v", err)
	}
	if _, err := merge(bob, carols.Number); err == nil || !strings.Contains(err.Error(), "asked for by carol") {
		t.Errorf("bob merged carol's work unreviewed: %v", err)
	}
	if _, err := env.Git.As("alice").Review(ctx, "homepage", "todo", carols.Number, gitserver.ReviewIn{State: gitserver.Approved}); err != nil {
		t.Fatal(err)
	}
	if out, err := merge(bob, carols.Number); err != nil || !strings.Contains(out, fmt.Sprintf("Merged homepage/todo#%d into dev with the account agent-homepage-dev", carols.Number)) {
		t.Errorf("bob's merge: %q %v", out, err)
	}
	// bob's own change into main: only admins, and only with ci green.
	if _, err := propose(bob, dev, "main", ""); err != nil {
		t.Fatal(err)
	}
	bobs := newest(env).Number
	if _, err := merge(bob, bobs); err == nil || !strings.Contains(err.Error(), "no grant to merge into main") {
		t.Errorf("bob merged into main: %v", err)
	}
	pass(t, env, bobs, "failure")
	if _, err := merge(alice, bobs); err == nil || !strings.Contains(err.Error(), "ci is failure") {
		t.Errorf("merged with a failing check: %v", err)
	}
	pass(t, env, bobs, "success")
	// It is bob's work, not alice's: she needs someone else's approval too.
	if _, err := merge(alice, bobs); err == nil || !strings.Contains(err.Error(), "asked for by bob") {
		t.Errorf("alice merged bob's work unreviewed: %v", err)
	}
	// Her own change she may put live herself.
	if _, err := propose(alice, dev, "main", ""); err != nil {
		t.Fatal(err)
	}
	hers := newest(env).Number
	pass(t, env, hers, "success")
	if out, err := merge(alice, hers); err != nil || !strings.Contains(out, "deploys") {
		t.Errorf("alice's own merge: %q %v", out, err)
	}
	for _, n := range []int64{carols.Number, hers} {
		if ch := env.Get("homepage", "todo", n); ch.State != gitserver.Merged || ch.Merged.By != "agent-homepage-dev" {
			t.Errorf("#%d: %s by %+v", n, ch.State, ch.Merged)
		}
	}

	// bob pushes onto alice's next change himself, past the gateway: it
	// holds his work now, and alice does not put it live alone.
	if _, err := propose(alice, dev, "main", ""); err != nil {
		t.Fatal(err)
	}
	next := newest(env)
	if _, err := env.Git.As("bob").Commit(ctx, "homepage", "todo", gitserver.CommitIn{Branch: next.Head, Message: "Mine",
		Files: []gitserver.FileChange{{Path: "bob.md", Content: []byte("bob\n")}}}); err != nil {
		t.Fatal(err)
	}
	pass(t, env, next.Number, "success")
	if _, err := merge(alice, next.Number); err == nil || !strings.Contains(err.Error(), "asked for by bob") {
		t.Errorf("alice merged what bob pushed onto her change: %v", err)
	}

	// A person may be called agent-something. Their own change is theirs
	// all the same: bob does not put it live unreviewed.
	env.Write("homepage", "todo", "change/agent-smith-1", "Smith", map[string]string{"smith.md": "s\n"})
	smith, err := env.Git.As("agent-smith").OpenChange(ctx, "homepage", "todo", gitserver.ChangeIn{Title: "Smith", Head: "change/agent-smith-1", Base: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := merge(bob, smith.Number); err == nil || !strings.Contains(err.Error(), "asked for by agent-smith") {
		t.Errorf("bob merged agent-smith's work unreviewed: %v", err)
	}

	// Without a person: the grant must allow it, for the routine's owner.
	night := Person{Name: AgentAccount(dev), Unattended: true, Owner: "bob", StartedBy: "routine homepage/dev/nightly"}
	if _, err := propose(night, dev, "dev", ""); err == nil || !strings.Contains(err.Error(), "unattended: true") {
		t.Errorf("unattended without the grant: %v", err)
	}
	dev.Grants[0].Unattended = true
	if out, err := propose(night, dev, "dev", ""); err != nil || !strings.Contains(out, "Branch: agent/dev/bob-") {
		t.Errorf("unattended: %q %v", out, err)
	}
	if body := newest(env).Body; !strings.Contains(body, "Asked by bob through homepage/dev, routine homepage/dev/nightly, with nobody watching.") {
		t.Errorf("unattended body: %q", body)
	}
	if _, err := tools.Call(ctx, night, dev, "screenshot", json.RawMessage(`{}`)); err == nil {
		t.Error("a screenshot without a person")
	}
}

func TestAgentAccountNames(t *testing.T) {
	if n := AgentAccount(&agents.Agent{Unit: "homepage", Name: "dev"}); n != "agent-homepage-dev" {
		t.Error(n)
	}
	long := AgentAccount(&agents.Agent{Unit: "a-very-long-unit-name", Name: "and-a-long-agent"})
	if len(long) > 40 || !strings.HasPrefix(long, "agent-") {
		t.Error(long)
	}
}

func TestServiceKeyRuns(t *testing.T) {
	m, _ := setup(t)
	m.ServiceKey = ServiceKey("pw")
	m.Agents = &Catalog{}
	m.Agents.Set([]agents.Agent{{Unit: "homepage", Name: "dev", Tools: []string{"list_repos"}, Routines: []agents.Routine{{Name: "n"}}}})
	call := func(h map[string]string) int {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
		r := httptest.NewRequest(http.MethodPost, "/mcp/homepage/dev", strings.NewReader(string(body)))
		for k, v := range h {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w.Code
	}
	if c := call(map[string]string{ServiceHeader: m.ServiceKey, OwnerHeader: "bob"}); c != http.StatusOK {
		t.Errorf("unattended run: %d", c)
	}
	if c := call(map[string]string{ServiceHeader: "wrong", OwnerHeader: "bob"}); c != http.StatusUnauthorized {
		t.Errorf("with a wrong key: %d", c)
	}
	if c := call(map[string]string{OwnerHeader: "bob"}); c != http.StatusUnauthorized {
		t.Errorf("without the key: %d", c)
	}
	m.ServiceKey = ""
	if c := call(map[string]string{ServiceHeader: "", OwnerHeader: "bob"}); c != http.StatusUnauthorized {
		t.Errorf("with no key configured: %d", c)
	}
}

// A routine running a chain of command merges only as far as the chain's
// merge says: never under review, under ask only after its owner answered.
// The agent service names the mode; nobody else can.
func TestAChainsMergeModeHoldsItsRoutines(t *testing.T) {
	tools := &Tools{}
	dev := &agents.Agent{Unit: "homepage", Name: "dev"}
	for _, c := range []struct {
		p    Person
		want string
	}{
		{Person{Unattended: true, Owner: "bob", Merge: agents.MergeReview}, "for people to review"},
		{Person{Unattended: true, Owner: "bob", Merge: agents.MergeAsk}, "ask bob with ask_person first"},
	} {
		_, err := tools.mergeChange(context.Background(), c.p, dev, "homepage", "site", 3)
		var r refused
		if !errors.As(err, &r) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.p.Merge, err)
		}
	}
	for header, want := range map[string]struct {
		mode     string
		answered bool
	}{
		"":             {"", false},
		"auto":         {agents.MergeAuto, false},
		"ask":          {agents.MergeAsk, false},
		"ask answered": {agents.MergeAsk, true},
		"whatever":     {agents.MergeReview, false}, // unknown: the strictest
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		if header != "" {
			r.Header.Set(MergeHeader, header)
		}
		if mode, answered := mergeOf(r); mode != want.mode || answered != want.answered {
			t.Errorf("%q: %q %v", header, mode, answered)
		}
	}
}

// A chain merging by itself (merge: auto, as a repo's updates may say)
// merges code only once its pipeline passed on the proposal.
func TestAutoMergesOnlyGreen(t *testing.T) {
	env, tools := grantsGit(t)
	dev := &agents.Agent{Unit: "homepage", Name: "dev", Tools: []string{"propose_patch", "merge_change"}, Grants: []agents.Grant{
		{Repo: "todo", Level: agents.LevelPropose, For: agents.ForEveryone},
		{Repo: "todo", Branch: "dev", Level: agents.LevelAutonomous, For: agents.ForMembers},
	}}
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "patch": aPatch(), "title": "Update x", "base": "dev"})
	if _, err := tools.Call(ctx, Person{Name: "bob", StartedBy: "person"}, dev, "propose_patch", raw); err != nil {
		t.Fatal(err)
	}
	n := newest(env).Number
	routine := Person{Name: "bob", StartedBy: "routine homepage/upkeep-todo-updates", Owner: "bob", Merge: agents.MergeAuto}
	for _, st := range []string{"pending", "failure"} {
		pass(t, env, n, st)
		_, err := tools.mergeChange(ctx, routine, dev, "homepage", "todo", int(n))
		var r refused
		if !errors.As(err, &r) || !strings.Contains(err.Error(), "its pipeline is "+st) || env.Get("homepage", "todo", n).State != gitserver.Open {
			t.Errorf("%s: %v", st, err)
		}
	}
	pass(t, env, n, "success")
	if _, err := tools.mergeChange(ctx, routine, dev, "homepage", "todo", int(n)); err != nil {
		t.Errorf("green: %v", err)
	}
}

func TestPrivateReposAreForTheUnitsPeople(t *testing.T) {
	_, tools := grantsGit(t)
	desk := &agents.Agent{Unit: "homepage", Name: "desk", Tools: []string{"propose_patch", "merge_change"}, Grants: []agents.Grant{
		{Repo: "secret", Level: agents.LevelPropose, For: agents.ForEveryone},
		{Repo: "secret", Branch: "dev", Level: agents.LevelAutonomous, For: agents.ForMembers},
	}}
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "secret", "patch": aPatch(), "title": "T"})
	if _, err := tools.Call(ctx, Person{Name: "carol"}, desk, "propose_patch", raw); err == nil || !strings.Contains(err.Error(), "carol cannot see homepage/secret") {
		t.Errorf("carol proposed to a repo she cannot see: %v", err)
	}
	raw, _ = json.Marshal(map[string]any{"unit": "homepage", "repo": "secret", "number": 1})
	if _, err := tools.Call(ctx, Person{Name: "carol"}, desk, "merge_change", raw); err == nil || !strings.Contains(err.Error(), "cannot see") {
		t.Errorf("carol learnt about a change she cannot see: %v", err)
	}
	problems, err := tools.Git.grantProblems(ctx, "homepage", []agents.Agent{*desk})
	if err != nil || len(problems) != 1 || !strings.Contains(problems[0], "secret is private") {
		t.Errorf("approval check: %v %v", problems, err)
	}
	if private, _ := tools.Git.AgentPrivate(ctx, desk); !private {
		t.Error("an agent with a grant on a private repo is not private")
	}
}

func TestPrivateAgentsReachOnlyTheRegistries(t *testing.T) {
	_, tools := grantsGit(t)
	g := tools.Git
	list := []agents.Agent{
		{Unit: "homepage", Name: "wide", Grants: []agents.Grant{{Repo: "secret", Level: agents.LevelPropose}}, Internet: agents.Internet{All: true}},
		{Unit: "homepage", Name: "listed", Visible: agents.VisibleMembers, Internet: agents.Internet{Domains: []string{"example.org"}}},
		{Unit: "homepage", Name: "builder", Grants: []agents.Grant{{Repo: "secret", Level: agents.LevelPropose}}, Internet: agents.Internet{Packages: true}},
		{Unit: "homepage", Name: "offline", Grants: []agents.Grant{{Repo: "secret", Level: agents.LevelPropose}}},
	}
	problems, err := g.grantProblems(context.Background(), "homepage", list)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 2 || !strings.HasPrefix(problems[0], "wide: wide reaches") || !strings.HasPrefix(problems[1], "listed: listed reaches") ||
		!strings.Contains(problems[0], "internet: packages") {
		t.Errorf("problems %q", problems)
	}
}

// Where the unit's agents decide, an agent without a grant merges a change
// of one of its people, with the platform's account and no approval;
// where people decide, it may not.
func TestAgentsDecide(t *testing.T) {
	env, tools := grantsGit(t)
	helper := &agents.Agent{Unit: "homepage", Name: "helper", Tools: []string{"propose_patch", "merge_change"}}
	ctx := context.Background()
	bob := Person{Name: "bob", StartedBy: "person"}
	patch := func(branch string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "patch": aPatch(), "title": "T", "base": "main", "branch": branch})
		return raw
	}
	if _, err := tools.Call(ctx, bob, helper, "propose_patch", patch("")); err != nil {
		t.Fatal(err)
	}
	bobs := newest(env)
	merge, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "number": bobs.Number})
	if _, err := tools.Call(ctx, bob, helper, "merge_change", merge); err == nil || !strings.Contains(err.Error(), "has no grant") {
		t.Fatalf("people decide: %v", err)
	}
	env.Write("homepage", "config", "main", "Agents decide", map[string]string{agents.AutonomyFile: agents.AutonomyText(agents.DecideAgents)})
	// Someone not in the unit gets nothing of it.
	if _, err := tools.Call(ctx, Person{Name: "carol", StartedBy: "person"}, helper, "merge_change", merge); err == nil || env.Get("homepage", "todo", bobs.Number).State != gitserver.Open {
		t.Errorf("carol, not in homepage, had an agent merge: %v", err)
	}
	// What the herald writes for the public goes on a branch of its own,
	// which no agent merges, even here.
	herald := &agents.Agent{Unit: "homepage", Name: "herald", Public: true, Tools: []string{"propose_patch"}}
	if _, err := tools.Call(ctx, bob, herald, "propose_patch", patch("")); err != nil {
		t.Fatal(err)
	}
	news := newest(env)
	if !strings.HasPrefix(news.Head, "public/herald/bob-") {
		t.Fatalf("the herald's branch: %s", news.Head)
	}
	raw, _ := json.Marshal(map[string]any{"unit": "homepage", "repo": "todo", "number": news.Number})
	if _, err := tools.Call(ctx, bob, helper, "merge_change", raw); err == nil || !strings.Contains(err.Error(), "speaks for homepage in public") {
		t.Errorf("an agent merged the herald's post: %v", err)
	}
	// Nor does it add to a change an agent may merge.
	if _, err := tools.Call(ctx, bob, herald, "propose_patch", patch(bobs.Head)); err == nil {
		t.Error("the herald added to an agent's change")
	}
	out, err := tools.Call(ctx, bob, helper, "merge_change", merge)
	if err != nil || !strings.Contains(out, "the human in the loop is off in homepage") {
		t.Fatalf("agents decide: %q %v", out, err)
	}
	if ch := env.Get("homepage", "todo", bobs.Number); ch.State != gitserver.Merged || ch.Merged.By != gittest.Platform {
		t.Errorf("merged: %s %+v", ch.State, ch.Merged)
	}
}

// The agent service acts for the person its note names, for as long as a
// turn may take; the note counts only with the service's key, unchanged and
// in time. A person's token that ended counts for nobody.
func TestANoteSaysWhoAsked(t *testing.T) {
	m, _ := setup(t)
	m.ServiceKey, m.NoteKey = ServiceKey("pw"), NoteKey("pw")
	alice := Person{Name: "alice", Email: "alice@example.com", Admin: true}
	good := WriteNote(m.NoteKey, alice, time.Now().Add(time.Hour))
	if p, err := ReadNote(m.NoteKey, good); err != nil || p != alice {
		t.Errorf("read %+v, %v", p, err)
	}
	body, sig, _ := strings.Cut(WriteNote(m.NoteKey, Person{Name: "bob"}, time.Now().Add(time.Hour)), ".")
	mixed, _, _ := strings.Cut(good, ".")
	call := func(key, note, token string) int {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
		for k, v := range map[string]string{ServiceHeader: key, NoteHeader: note, "Authorization": token} {
			if v != "" {
				r.Header.Set(k, v)
			}
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		what, key, note, token string
		want                   int
	}{
		{"the agent service's note", m.ServiceKey, good, "", http.StatusOK},
		{"without the service's key", "", good, "", http.StatusUnauthorized},
		{"with a wrong key", "wrong", good, "", http.StatusUnauthorized},
		{"alice's words under bob's signature", m.ServiceKey, mixed + "." + sig, "", http.StatusUnauthorized},
		{"unsigned", m.ServiceKey, body, "", http.StatusUnauthorized},
		{"signed with the service's key", m.ServiceKey, WriteNote(m.ServiceKey, alice, time.Now().Add(time.Hour)), "", http.StatusUnauthorized},
		{"run out", m.ServiceKey, WriteNote(m.NoteKey, alice, time.Now().Add(-2*time.Second)), "", http.StatusUnauthorized},
		{"a token that ended, from the service", m.ServiceKey, "", "Bearer expired", http.StatusUnauthorized},
	} {
		if got := call(c.key, c.note, c.token); got != c.want {
			t.Errorf("%s: %d, want %d", c.what, got, c.want)
		}
	}
	// A gateway without a note key takes none, also one signed with nothing.
	if _, err := ReadNote("", WriteNote("", alice, time.Now().Add(time.Hour))); err == nil {
		t.Error("a note without a key was taken")
	}
}

// newestOf is the newest change of unit/repo.
func newestOf(env *gittest.Env, unit, repo string) *gitserver.ChangeOut {
	var n int64
	for _, c := range env.Changes(unit, repo, "all") {
		n = max(n, c.Number)
	}
	return env.Get(unit, repo, n)
}
