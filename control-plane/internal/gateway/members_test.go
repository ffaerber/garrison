package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/gitserver/gittest"
)

func TestParseRoster(t *testing.T) {
	r, err := ParseRoster([]byte("# comment\nadmins: [alice]\nmembers:\n  - bob\n"))
	if err != nil || r.Role("alice") != "admin" || r.Role("bob") != "member" || r.Role("carol") != "" {
		t.Fatalf("roster = %+v, err %v", r, err)
	}
	for name, doc := range map[string]string{
		"no admin":       "admins: []\nmembers: [bob]\n",
		"listed twice":   "admins: [alice]\nmembers: [alice]\n",
		"not a username": "admins: [\"alice; rm\"]\n",
		"unknown key":    "admins: [alice]\nowners: [bob]\n",
		"not yaml":       "admins: [alice\n",
	} {
		if _, err := ParseRoster([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestChanged(t *testing.T) {
	before := Roster{Admins: []string{"alice"}, Members: []string{"bob"}}
	after := Roster{Admins: []string{"alice", "bob"}, Members: []string{"carol"}}
	if got := strings.Join(Changed(before, after), " "); got != "bob carol" {
		t.Errorf("changed = %q", got)
	}
	if len(Changed(before, before)) != 0 {
		t.Error("no change reported as change")
	}
}

func TestApproval(t *testing.T) {
	base := Roster{Admins: []string{"alice", "carol"}, Members: []string{"bob"}}
	makeBobAdmin := Roster{Admins: []string{"alice", "carol", "bob"}}
	demoteCarol := Roster{Admins: []string{"alice"}, Members: []string{"bob", "carol"}}
	roots := []string{"admin", "alice"}
	for _, c := range []struct {
		name      string
		head      Roster
		author    string
		approvers []string
		ok        bool
		pushers   []string
	}{
		{"nobody approved", makeBobAdmin, "bob", nil, false, nil},
		{"bob approves his own promotion", makeBobAdmin, "bob", []string{"bob"}, false, nil},
		{"another admin approves bob's promotion", makeBobAdmin, "bob", []string{"carol"}, true, nil},
		{"the author approves", demoteCarol, "alice", []string{"alice"}, false, nil},
		{"carol approves her own demotion", demoteCarol, "alice", []string{"carol"}, false, nil},
		{"a member approves", demoteCarol, "alice", []string{"bob"}, false, nil},
		{"a root admin approves", demoteCarol, "alice", []string{"admin"}, true, nil},
		{"one good approval among bad ones", demoteCarol, "alice", []string{"carol", "bob", "admin"}, true, nil},
		// carol pushed onto bob's pull request: her approval is of her own work.
		{"an admin who pushed to it approves", makeBobAdmin, "bob", []string{"carol"}, false, []string{"carol"}},
		{"another admin approves what carol pushed to", makeBobAdmin, "bob", []string{"carol", "alice"}, true, []string{"bob", "carol"}},
	} {
		ok, why := Approval(base, c.head, append([]string{c.author}, c.pushers...), c.approvers, roots)
		if ok != c.ok {
			t.Errorf("%s: %v (%s)", c.name, ok, why)
		}
	}
	_, why := Approval(base, demoteCarol, []string{"alice"}, []string{"carol"}, roots)
	if !strings.Contains(why, "carol's own role changes") || !strings.Contains(why, "changes: carol") {
		t.Errorf("reason = %q", why)
	}
}

func TestOnePersonApprovesTheirOwn(t *testing.T) {
	solo := Roster{Admins: []string{"alice"}}
	roots := []string{"admin"}
	for _, c := range []struct {
		name    string
		head    Roster
		authors []string
		ok      bool
	}{
		{"her own routine", solo, []string{"alice"}, true},
		{"she adds bob", Roster{Admins: []string{"alice"}, Members: []string{"bob"}}, []string{"alice"}, true},
		{"she hands it to bob", Roster{Admins: []string{"bob"}, Members: []string{"alice"}}, []string{"alice"}, false},
		{"bob's, who is not in it", solo, []string{"bob"}, false},
		{"a root admin pushed to hers", solo, []string{"alice", "admin"}, false},
		{"an agent's account's", solo, []string{"agent-lab-operator"}, false},
	} {
		if ok, why := Approval(solo, c.head, c.authors, nil, roots); ok != c.ok {
			t.Errorf("%s: %v (%s)", c.name, ok, why)
		}
	}
	// Two people: the other approves, as before.
	two := Roster{Admins: []string{"alice"}, Members: []string{"bob"}}
	if ok, _ := Approval(two, two, []string{"alice"}, nil, roots); ok {
		t.Error("with two people, alice's own went in unapproved")
	}
}

func TestSameRule(t *testing.T) {
	want := &gitserver.Rule{Branch: "main", Push: []string{}, Approvals: 1, Mergers: []string{"admins", "root"}}
	have := &gitserver.Rule{Branch: "main", Approvals: 1, Mergers: []string{"root", "admins"}}
	if !sameRule(want, have) {
		t.Fatal("same rule seen as different")
	}
	have.Approvals = 2
	if sameRule(want, have) {
		t.Fatal("changed approvals not seen")
	}
	have.Approvals = 1
	have.Mergers = []string{"admins"}
	if sameRule(want, have) {
		t.Fatal("missing role not seen")
	}
	if sameRule(want, nil) || !sameRule(nil, nil) {
		t.Fatal("no rule")
	}
}

// An admin who pushes onto someone else's pull request on config cannot be
// the one who approves it: the approval would be of their own work.
func TestWhoPushedToAConfigChangeDoesNotApproveIt(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Unit("homepage", []string{"bob", "carol", "dave"}, []string{"alice"})
	env.Repo("homepage", "config", map[string]string{"members.yaml": "admins: [bob, carol, dave]\nmembers: [alice]\n"})
	// An earlier branch of the same name, by dave, was deleted.
	if _, err := env.Git.As("dave").Commit(ctx, "homepage", "config", gitserver.CommitIn{Branch: "main", NewBranch: "change/alice-1", Message: "Dave's",
		Files: []gitserver.FileChange{{Path: "dave.md", Content: []byte("d\n")}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.Git.As("dave").DeleteBranch(ctx, "homepage", "config", "change/alice-1"); err != nil {
		t.Fatal(err)
	}
	ch := env.Change("alice", "homepage", "config", "change/alice-1", "Routines", "", map[string]string{"routines.yaml": "[]\n"})
	if _, err := env.Git.As("bob").Commit(ctx, "homepage", "config", gitserver.CommitIn{Branch: ch.Head, Message: "Bob's",
		Files: []gitserver.FileChange{{Path: "routines.yaml", Content: []byte("[] # bob\n")}}}); err != nil {
		t.Fatal(err)
	}
	approve := func(who string) {
		t.Helper()
		if _, err := env.Git.As(who).Review(ctx, "homepage", "config", ch.Number, gitserver.ReviewIn{State: gitserver.Approved}); err != nil {
			t.Fatal(err)
		}
	}
	m := &Members{Git: g, posted: map[string]string{}}
	base := Roster{Admins: []string{"bob", "carol", "dave"}, Members: []string{"alice"}}
	last := func() string {
		t.Helper()
		if err := m.approvals(ctx, "homepage", &base, nil); err != nil {
			t.Fatal(err)
		}
		checks, _ := env.Git.Checks(ctx, "homepage", "config", env.Get("homepage", "config", ch.Number).HeadSHA)
		for _, c := range checks {
			if c.Context == ApprovalContext {
				return c.State + ": " + c.Description
			}
		}
		return ""
	}
	// bob pushed to alice's change, then approved it.
	approve("bob")
	if got := last(); !strings.HasPrefix(got, "pending: ") || !strings.Contains(got, "bob pushed to it") {
		t.Fatalf("bob's approval of what he pushed: %q", got)
	}
	// dave pushed only to an earlier branch of that name: his approval counts.
	approve("dave")
	if got := last(); got != "success: approved by dave" {
		t.Errorf("dave's approval: %q", got)
	}
}

// main of a unit's app repos is free for one person, and takes only
// approved pull requests once there are two; config keeps its own rule.
func TestAppReposOfSeveralPeopleNeedApprovals(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Unit("lab", []string{"alice"}, []string{"bob"})
	for _, r := range []string{"config", "example", "notes"} {
		env.Repo("lab", r, map[string]string{"README.md": r + "\n"})
	}
	m := &Members{Git: g}
	rule := func(repo string) *gitserver.Rule {
		r, err := env.Git.Repo(ctx, "lab", repo)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range r.Rules {
			if x.Branch == "main" {
				return &x
			}
		}
		return nil
	}

	// alice alone: main of each app repo, not config, takes only changes
	// whose build passed, and nobody has to approve.
	if err := m.protectApps(ctx, "lab", Roster{Admins: []string{"alice"}}, false); err != nil {
		t.Fatal(err)
	}
	if r := rule("example"); rule("config") != nil || r == nil || !r.Build || r.Approvals != 0 || !slices.Equal(r.Push, []string{m.Git.User}) {
		t.Fatalf("alone: config %+v, example %+v", rule("config"), r)
	}
	// bob joins: another of them approves too.
	if err := m.protectApps(ctx, "lab", Roster{Admins: []string{"alice"}, Members: []string{"bob"}}, false); err != nil {
		t.Fatal(err)
	}
	if r := rule("example"); rule("notes") == nil || !r.Build || r.Approvals != 1 || !r.DismissStale || !r.Rejections {
		t.Errorf("rule: %+v", r)
	}
	// Someone loosens it by hand: put back.
	loose := []gitserver.Rule{{Branch: "main", Push: []string{"bob"}}}
	env.Git.PutRepo(ctx, "lab", "notes", gitserver.RepoIn{Rules: &loose})
	m.protectApps(ctx, "lab", Roster{Admins: []string{"alice", "bob"}}, false)
	if r := rule("notes"); slices.Contains(r.Push, "bob") || r.Approvals != 1 || !r.Build {
		t.Errorf("not put back: %+v", r)
	}
	// The agents decide: nobody approves, and the build still must pass.
	m.protectApps(ctx, "lab", Roster{Admins: []string{"alice", "bob"}}, true)
	if r := rule("notes"); r == nil || r.Approvals != 0 || !r.Build {
		t.Errorf("where agents decide: %+v", r)
	}
	// bob leaves: no approval again. Being listed twice does not make two people.
	m.protectApps(ctx, "lab", Roster{Admins: []string{"alice"}, Members: []string{"alice"}}, false)
	if r := rule("example"); r == nil || r.Approvals != 0 {
		t.Errorf("alone again: %+v", r)
	}
}

// A config repo whose files did not go in is taken away again, so that the
// next pass makes it anew rather than take it as set up; files that go in
// on a second try keep it.
func TestAConfigRepoWithoutItsFilesGoesAgain(t *testing.T) {
	env, _ := newGit(t)
	env.Unit("lab", []string{"alice"}, nil)
	// Commits fail while failures lasts; all else goes to the Git server.
	var mu sync.Mutex
	failures := 0
	var commits int
	target, _ := url.Parse(env.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commits") && r.Method == http.MethodPost {
			mu.Lock()
			commits++
			fail := failures > 0
			if fail {
				failures--
			}
			mu.Unlock()
			if fail {
				http.Error(w, `{"error":"push rejected"}`, http.StatusInternalServerError)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	m := &Members{Git: &Git{Git: &gitserver.Client{URL: srv.URL, ServiceKey: gittest.Key}, User: gittest.Platform}, RetryWait: time.Millisecond}
	files := map[string]string{"members.yaml": "admins: [alice]\n", "README.md": "# lab\n"}
	ctx := context.Background()

	failures = 1
	if err := m.createConfig(ctx, "lab", "d", "m", files); err != nil {
		t.Fatalf("second try: %v", err)
	}
	if commits != 2 || env.Read("lab", "config", "members.yaml", "main") != files["members.yaml"] {
		t.Fatalf("%d commits", commits)
	}
	if cs, _ := env.Git.Commits(ctx, "lab", "config", "main", "", 5); len(cs) != 1 {
		t.Errorf("made with %d commits, not one", len(cs))
	}
	if err := env.Git.DeleteRepo(ctx, "lab", "config"); err != nil {
		t.Fatal(err)
	}

	commits, failures = 0, 3
	if err := m.createConfig(ctx, "lab", "d", "m", files); err == nil || !strings.Contains(err.Error(), "taken away again") {
		t.Fatalf("err: %v", err)
	}
	if _, err := env.Git.Repo(ctx, "lab", "config"); !errors.Is(err, gitserver.ErrNotFound) || commits != 3 {
		t.Fatalf("still there: %v, %d commits", err, commits)
	}
}

// Every repo of a unit deletes a pull request's branch when it is
// merged, but one an app deploys from a branch besides main keeps it; the
// sync sets those that differ, and leaves archived ones.
func TestMergedBranchesAreDeleted(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Repo("todo", "config", map[string]string{"stacks/web.yaml": "source: app\nentrypoint: web\nservices:\n  web: { image: \"{{registry}}/todo/app:{{commit}}\", port: 8080 }\nenvironments:\n  main: {}\n  dev: {}\n"})
	keep, yes := true, true
	for _, r := range []string{"notes", "app", "old"} {
		env.Repo("todo", r, nil)
	}
	env.Git.PutRepo(ctx, "todo", "notes", gitserver.RepoIn{KeepBranches: &keep})
	env.Git.PutRepo(ctx, "todo", "old", gitserver.RepoIn{KeepBranches: &keep, Archived: &yes})
	m := &Members{Git: g}
	m.deleteMerged(ctx, "todo")
	for repo, want := range map[string]bool{"config": false, "notes": false, "app": true, "old": true} {
		if r, err := env.Git.Repo(ctx, "todo", repo); err != nil || r.KeepBranches != want {
			t.Errorf("%s keeps branches: %v %v", repo, r.KeepBranches, err)
		}
	}
}

// create_branch makes the branch as the person and, when a stack deploys
// it, says where; a branch that exists is refused in plain words.
func TestCreateBranchSaysWhereItDeploys(t *testing.T) {
	env, g := newGit(t)
	ctx := context.Background()
	env.Unit("todo", []string{"alice"}, nil)
	env.Repo("todo", "app", map[string]string{"README.md": "app\n"})
	env.Repo("todo", "config", map[string]string{"stacks/web.yaml": "source: app\nentrypoint: web\nservices:\n  web: { image: \"{{registry}}/todo/app:{{commit}}\", port: 8080 }\nenvironments:\n  main: {}\n  dev: {}\n"})
	tools := &Tools{Git: g, Dashboard: "https://garrison.example.test"}
	out, err := tools.createBranch(ctx, Person{Name: "alice"}, args{Unit: "todo", Repo: "app", Branch: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{env.URL + "/todo/app/src/branch/dev", "https://dev-web.todo.example.test/", "environment dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("answer lacks %q:\n%s", want, out)
		}
	}
	if r, _ := env.Git.Repo(ctx, "todo", "app"); !slices.Contains(r.Pushers["dev"], "alice") {
		t.Errorf("made by %v", r.Pushers)
	}
	if _, err := tools.createBranch(ctx, Person{Name: "alice"}, args{Unit: "todo", Repo: "app", Branch: "main"}); err == nil || !strings.Contains(err.Error(), "already has a branch main") {
		t.Errorf("an existing branch: %v", err)
	}
	if _, err := tools.createBranch(ctx, Person{Name: "alice"}, args{Unit: "todo", Repo: "app", Branch: "change/x"}); err == nil {
		t.Error("a change/ branch was made")
	}
}

// The platform's account counts as a root admin, though the Git server
// stores no account of it; a locked root admin does not.
func TestThePlatformIsARootAdmin(t *testing.T) {
	users := []gitserver.Account{{Name: "alice", Root: true}, {Name: "bob"}, {Name: "carol", Root: true, Locked: true}}
	roots := rootsOf(users, "admin")
	if strings.Join(roots, ",") != "alice,admin" {
		t.Fatalf("roots: %v", roots)
	}
	if got := people(roots, "admin"); strings.Join(got, ",") != "alice" {
		t.Errorf("the people among them: %v", got)
	}
	ok, why := Approval(Roster{Admins: []string{"alice"}}, Roster{Admins: []string{"alice"}, Members: []string{"bob"}}, []string{"alice"}, []string{"admin"}, roots)
	if !ok {
		t.Errorf("the platform's approval: %s", why)
	}
}
