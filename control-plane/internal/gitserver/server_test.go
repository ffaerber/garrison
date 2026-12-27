package gitserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testServer runs a server with alice (admin of todo), bob (member) and
// carol (no one there), and the repo todo/app with a README on main.
type testServer struct {
	*Server
	http *httptest.Server
	c    *Client
	mu   sync.Mutex
	evs  []Event
}

func newServer(t *testing.T) *testServer {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "garrison.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{Store: st, Root: filepath.Join(dir, "repos"), ServiceKey: "key", Platform: "garrison"}
	ts := &testServer{Server: s}
	ts.http = httptest.NewServer(s.Handler())
	t.Cleanup(ts.http.Close)
	s.URL = ts.http.URL
	ts.c = &Client{URL: ts.http.URL, ServiceKey: "key"}
	ch, _, stop := s.Events.Subscribe(0)
	t.Cleanup(stop)
	go func() {
		for e := range ch {
			ts.mu.Lock()
			ts.evs = append(ts.evs, e)
			ts.mu.Unlock()
		}
	}()
	for _, n := range []string{"alice", "bob", "carol"} {
		if _, err := ts.c.PutAccount(ctx, n, AccountIn{Kind: KindPerson}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ts.c.PutUnit(ctx, "todo", UnitIn{Admins: []string{"alice"}, Members: []string{"bob"}}); err != nil {
		t.Fatal(err)
	}
	// Only a unit's admins make its repos.
	if _, err := ts.c.As("bob").PutRepo(ctx, "todo", "app", RepoIn{Private: ptr(true)}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a member made a repo: %v", err)
	}
	if _, err := ts.c.As("alice").PutRepo(ctx, "todo", "app", RepoIn{Private: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.c.As("alice").Commit(ctx, "todo", "app", CommitIn{Message: "Start", Files: []FileChange{file("README.md", "todo\n")}}); err != nil {
		t.Fatal(err)
	}
	return ts
}

func ptr[T any](v T) *T { return &v }

// events waits a moment for the events of kind.
func (ts *testServer) events(kind string) []Event {
	deadline := time.Now().Add(2 * time.Second)
	for {
		ts.mu.Lock()
		var out []Event
		for _, e := range ts.evs {
			if e.Kind == kind {
				out = append(out, e)
			}
		}
		ts.mu.Unlock()
		if len(out) > 0 || time.Now().After(deadline) {
			return out
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func wantErr(t *testing.T, err, kind error, what string) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("%s: want %v, got %v", what, kind, err)
	}
}

func TestRights(t *testing.T) {
	ts := newServer(t)
	carol := ts.c.As("carol")
	_, err := carol.Repo(ctx, "todo", "app")
	wantErr(t, err, ErrNotFound, "carol sees a private repo")
	repos, _ := carol.Repos(ctx, "todo")
	if len(repos) != 0 {
		t.Fatalf("carol lists %v", repos)
	}
	_, err = carol.PutRepo(ctx, "todo", "site", RepoIn{})
	wantErr(t, err, ErrForbidden, "carol makes a repo in todo")
	// A public repo is readable by everyone signed in, writable by nobody else.
	ts.c.As("alice").PutRepo(ctx, "todo", "site", RepoIn{})
	if _, err := carol.Repo(ctx, "todo", "site"); err != nil {
		t.Fatalf("carol reads a public repo: %v", err)
	}
	_, err = carol.MakeBranch(ctx, "todo", "site", "x", "")
	wantErr(t, err, ErrForbidden, "carol writes to it")
	// A grant gives an agent write in one repo.
	ts.c.PutAccount(ctx, "agent-todo-coder", AccountIn{Kind: KindAgent})
	_, err = ts.c.As("bob").PutRepo(ctx, "todo", "app", RepoIn{Access: &map[string]Level{"agent-todo-coder": Write}})
	wantErr(t, err, ErrForbidden, "bob gives rights")
	if _, err := ts.c.PutRepo(ctx, "todo", "app", RepoIn{Access: &map[string]Level{"agent-todo-coder": Write}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.c.As("agent-todo-coder").MakeBranch(ctx, "todo", "app", "agent/fix", "main"); err != nil {
		t.Fatalf("the agent branches: %v", err)
	}
	// A root admin may do anything everywhere.
	ts.c.PutAccount(ctx, "root1", AccountIn{Kind: KindPerson, Root: true})
	if r, err := ts.c.As("root1").Repo(ctx, "todo", "app"); err != nil || r.Level != Admin {
		t.Fatalf("root: %+v %v", r, err)
	}
	// Archived: read only, even for its admin.
	ts.c.As("alice").PutRepo(ctx, "todo", "site", RepoIn{Archived: ptr(true)})
	_, err = ts.c.As("alice").MakeBranch(ctx, "todo", "site", "y", "")
	wantErr(t, err, ErrForbidden, "a branch in an archived repo")
}

func TestChangeAndMerge(t *testing.T) {
	ts := newServer(t)
	bob, alice := ts.c.As("bob"), ts.c.As("alice")
	rules := []Rule{{Branch: "main", Push: []string{"garrison"}, Approvals: 1, Approvers: []string{"admins"}, Checks: []string{"garrison/approval"}, Rejections: true, DismissStale: true}}
	if _, err := ts.c.PutRepo(ctx, "todo", "app", RepoIn{Rules: &rules}); err != nil {
		t.Fatal(err)
	}
	_, err := bob.Commit(ctx, "todo", "app", CommitIn{Message: "direct", Files: []FileChange{file("a", "1")}})
	wantErr(t, err, ErrForbidden, "bob commits to protected main")
	wantErr(t, bob.DeleteBranch(ctx, "todo", "app", "main"), ErrForbidden, "bob deletes main")
	// The platform may write main directly (the secrets).
	if _, err := ts.c.Commit(ctx, "todo", "app", CommitIn{Message: "secret", Files: []FileChange{file("secrets/x.yaml", "enc")}}); err != nil {
		t.Fatalf("the platform commits to main: %v", err)
	}
	if _, err := bob.Commit(ctx, "todo", "app", CommitIn{Branch: "main", NewBranch: "fix", Message: "Fix", Files: []FileChange{file("main.go", "package main\n")}}); err != nil {
		t.Fatal(err)
	}
	ch, err := bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "Fix it", Head: "fix", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Number != 1 || ch.Status.Mergeable || len(ch.Status.Why) != 2 {
		t.Fatalf("a new change: %+v", ch.Status)
	}
	_, err = bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "Again", Head: "fix", Base: "main"})
	wantErr(t, err, ErrExists, "the same branch proposed twice")
	_, err = bob.Review(ctx, "todo", "app", 1, ReviewIn{State: Approved})
	wantErr(t, err, ErrForbidden, "bob approves his own")
	// carol cannot even see it; bob's colleague as a member: approval does
	// not count, as only admins approve.
	ts.c.PutAccount(ctx, "dave", AccountIn{Kind: KindPerson})
	ts.c.PutUnit(ctx, "todo", UnitIn{Admins: []string{"alice"}, Members: []string{"bob", "dave"}})
	if rv, err := ts.c.As("dave").Review(ctx, "todo", "app", 1, ReviewIn{State: Approved}); err != nil || rv.Counts {
		t.Fatalf("dave's approval: %+v %v", rv, err)
	}
	if _, err := alice.Review(ctx, "todo", "app", 1, ReviewIn{State: Approved, Body: "fine"}); err != nil {
		t.Fatal(err)
	}
	got, _ := bob.Change(ctx, "todo", "app", 1)
	if got.Status.Approvals != 1 || got.Status.Mergeable {
		t.Fatalf("approved, check missing: %+v", got.Status)
	}
	_, err = bob.Merge(ctx, "todo", "app", 1, MergeIn{})
	wantErr(t, err, ErrConflict, "a merge before the check")
	if !strings.Contains(err.Error(), "garrison/approval has not run") {
		t.Fatalf("why: %v", err)
	}
	ts.c.SetCheck(ctx, "todo", "app", got.HeadSHA, CheckIn{Context: "garrison/approval", State: Success})
	// A new commit on its head: the approval of the old head no longer counts.
	bob.Commit(ctx, "todo", "app", CommitIn{Branch: "fix", Message: "More", Files: []FileChange{file("b", "2")}})
	got, _ = bob.Change(ctx, "todo", "app", 1)
	if got.Status.Approvals != 0 || len(ts.events(EvChangeUpdated)) != 1 {
		t.Fatalf("after a new commit: %+v", got.Status)
	}
	alice.Review(ctx, "todo", "app", 1, ReviewIn{State: Approved})
	ts.c.SetCheck(ctx, "todo", "app", got.HeadSHA, CheckIn{Context: "garrison/approval", State: Success})
	_, err = bob.Merge(ctx, "todo", "app", 1, MergeIn{Head: "0000000000000000000000000000000000000001"})
	wantErr(t, err, ErrConflict, "a merge of another head than approved")
	merged, err := bob.Merge(ctx, "todo", "app", 1, MergeIn{})
	if err != nil {
		t.Fatal(err)
	}
	if merged.State != Merged || merged.Merged.By != "bob" {
		t.Fatalf("merged: %+v", merged.Change)
	}
	if data, _ := bob.Read(ctx, "todo", "app", "b", "main"); string(data) != "2" {
		t.Fatalf("main after the merge has b = %q", data)
	}
	branches, _ := bob.Branches(ctx, "todo", "app")
	if len(branches) != 1 || !branches[0].Protected {
		t.Fatalf("the merged branch stays: %+v", branches)
	}
	if e := ts.events(EvChangeMerged); len(e) != 1 || e[0].Change != 1 {
		t.Fatalf("merged events: %+v", e)
	}
}

func TestConflictAndRejection(t *testing.T) {
	ts := newServer(t)
	bob, alice := ts.c.As("bob"), ts.c.As("alice")
	rules := []Rule{{Branch: "main", Approvals: 0, Rejections: true}}
	ts.c.PutRepo(ctx, "todo", "app", RepoIn{Rules: &rules})
	bob.Commit(ctx, "todo", "app", CommitIn{NewBranch: "a", Message: "a", Files: []FileChange{file("README.md", "A\n")}})
	bob.Commit(ctx, "todo", "app", CommitIn{NewBranch: "b", Message: "b", Files: []FileChange{file("README.md", "B\n")}})
	bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "A", Head: "a"})
	bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "B", Head: "b"})
	alice.Review(ctx, "todo", "app", 2, ReviewIn{State: Rejected, Body: "no"})
	if _, err := bob.Merge(ctx, "todo", "app", 1, MergeIn{}); err != nil {
		t.Fatal(err)
	}
	got, _ := bob.Change(ctx, "todo", "app", 2)
	if !got.Status.Conflicts || len(got.Status.Rejected) != 1 || got.Status.Mergeable {
		t.Fatalf("B: %+v", got.Status)
	}
	if !strings.Contains(strings.Join(got.Status.Why, ";"), "README.md") {
		t.Fatalf("why: %v", got.Status.Why)
	}
	if err := bob.CloseChange(ctx, "todo", "app", 2); err != nil {
		t.Fatal(err)
	}
	if all, _ := bob.Changes(ctx, "todo", "app", ChangeQuery{State: "all"}); len(all) != 2 || all[0].State != Closed || all[1].State != Merged {
		t.Fatalf("all changes: %+v", all)
	}
}

// git runs git as a person would, in dir.
func git(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), "GIT_AUTHOR_NAME=bob", "GIT_AUTHOR_EMAIL=bob@x", "GIT_COMMITTER_NAME=bob", "GIT_COMMITTER_EMAIL=bob@x")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestGitOverHTTP(t *testing.T) {
	ts := newServer(t)
	rules := []Rule{{Branch: "main", Approvals: 0}}
	ts.c.PutRepo(ctx, "todo", "app", RepoIn{Rules: &rules})
	tok, err := ts.c.As("bob").MakeToken(ctx, "bob", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	_, err = ts.c.As("bob").MakeToken(ctx, "alice", "theirs")
	wantErr(t, err, ErrForbidden, "bob makes alice a token")
	u, _ := url.Parse(ts.http.URL)
	u.User = url.UserPassword("bob", tok.Secret)
	remote := u.String() + "/todo/app.git"
	work := t.TempDir()
	if out, err := git(t, work, "clone", "-q", remote, "app"); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	app := filepath.Join(work, "app")
	if b, _ := os.ReadFile(filepath.Join(app, "README.md")); string(b) != "todo\n" {
		t.Fatalf("cloned README: %q", b)
	}
	os.WriteFile(filepath.Join(app, "x.txt"), []byte("x\n"), 0o644)
	git(t, app, "add", ".")
	git(t, app, "commit", "-qm", "x")
	out, err := git(t, app, "push", "-q", "origin", "HEAD:main")
	if err == nil || !strings.Contains(out, "protected") {
		t.Fatalf("a push to protected main: %v\n%s", err, out)
	}
	if out, err := git(t, app, "push", "-q", "origin", "HEAD:feature"); err != nil {
		t.Fatalf("a push to a branch: %v\n%s", err, out)
	}
	if e := ts.events(EvBranchCreated); len(e) != 2 || e[1].Branch != "feature" || e[1].Actor != "bob" {
		t.Fatalf("branch events: %+v", e)
	}
	if e := ts.events(EvPush); len(e) == 0 || e[len(e)-1].Commits[0] != "x" {
		t.Fatalf("push events: %+v", e)
	}
	// A push over git's buffer (1 MB) comes chunked, through the CGI too.
	big := make([]byte, 3<<20)
	rand.Read(big)
	os.WriteFile(filepath.Join(app, "big.bin"), big, 0o644)
	git(t, app, "add", ".")
	git(t, app, "commit", "-qm", "big")
	if out, err := git(t, app, "push", "-q", "origin", "HEAD:big"); err != nil {
		t.Fatalf("a push of 3 MB: %v\n%s", err, out)
	}
	git(t, app, "reset", "-q", "--hard", "HEAD~1")
	out, err = git(t, app, "push", "-q", "origin", ":main")
	if err == nil {
		t.Fatalf("main deleted: %s", out)
	}
	// carol's token reaches nothing private; a wrong token nothing at all.
	ctok, _ := ts.c.As("carol").MakeToken(ctx, "carol", "x")
	u.User = url.UserPassword("carol", ctok.Secret)
	if out, err := git(t, work, "clone", "-q", u.String()+"/todo/app.git", "c"); err == nil {
		t.Fatalf("carol clones a private repo: %s", out)
	}
	u.User = url.UserPassword("bob", "gt_wrong")
	if out, err := git(t, work, "ls-remote", u.String()+"/todo/app.git"); err == nil {
		t.Fatalf("a wrong token: %s", out)
	}
	// A change of the pushed branch, then a direct push to it updates it.
	bob := ts.c.As("bob")
	if _, err := bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "X", Head: "feature"}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(app, "y.txt"), []byte("y\n"), 0o644)
	git(t, app, "add", ".")
	git(t, app, "commit", "-qm", "y")
	u.User = url.UserPassword("bob", tok.Secret)
	git(t, app, "remote", "set-url", "origin", u.String()+"/todo/app.git")
	if out, err := git(t, app, "push", "-q", "origin", "HEAD:feature"); err != nil {
		t.Fatalf("push: %v %s", err, out)
	}
	ch, _ := bob.Change(ctx, "todo", "app", 1)
	head, _ := git(t, app, "rev-parse", "HEAD")
	if ch.HeadSHA != strings.TrimSpace(head) || !ch.Status.Mergeable {
		t.Fatalf("the change after a push: %s %+v", ch.HeadSHA, ch.Status)
	}
}

func TestEventsStream(t *testing.T) {
	ts := newServer(t)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan Event, 10)
	go ts.c.Events(c, 0, func(e Event) { got <- e })
	time.Sleep(100 * time.Millisecond)
	ts.c.As("bob").MakeBranch(ctx, "todo", "app", "dev", "main")
	select {
	case e := <-got:
		if e.Kind != EvBranchCreated || e.Branch != "dev" {
			t.Fatalf("event: %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
	_, err := ts.c.As("bob").Events(c, 0, func(Event) {})
	wantErr(t, err, ErrForbidden, "a person listens to every event")
}

func TestABrowserIsSentToTheApp(t *testing.T) {
	s := &Server{App: "https://app.garrison.example.com/"}
	for path, want := range map[string]string{
		"/todo/app/changes/4":      "https://app.garrison.example.com/c/todo/app/4",
		"/todo/app/changes/x":      "https://app.garrison.example.com/u/todo",
		"/todo/app/builds/12":      "https://app.garrison.example.com/b/todo/app/12",
		"/todo/app":                "https://app.garrison.example.com/u/todo",
		"/Todo":                    "https://app.garrison.example.com/u/todo",
		"/":                        "https://app.garrison.example.com/",
		"/user/login":              "https://app.garrison.example.com/u/user",
		"/../etc/passwd/changes/1": "https://app.garrison.example.com/",
	} {
		if got := s.pageOf(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

func TestAReleaseHasItsNotes(t *testing.T) {
	c := newServer(t).c.As("alice")
	if err := c.MakeRelease(ctx, "todo", "app", "v1", "main", "Lists can be shared."); err != nil {
		t.Fatal(err)
	}
	tags, err := c.Tags(ctx, "todo", "app")
	if err != nil || len(tags) != 1 || tags[0].Name != "v1" || tags[0].Message != "Lists can be shared." || tags[0].SHA == "" {
		t.Fatalf("%v %+v", err, tags)
	}
	if err := c.MakeRelease(ctx, "todo", "app", "v1", "main", "Again"); !errors.Is(err, ErrExists) {
		t.Errorf("the same tag again: %v", err)
	}
}

func TestActingAsThePlatformsAccountIsThePlatform(t *testing.T) {
	ts := newServer(t)
	units, err := ts.c.As("garrison").Units(ctx)
	if err != nil || len(units) != 1 {
		t.Fatalf("%v %v", err, units)
	}
	if a, err := ts.c.Account(ctx, "garrison"); err != nil || !a.Root {
		t.Errorf("the platform's account: %v %+v", err, a)
	}
	if _, err := ts.c.As("nobody").Units(ctx); !errors.Is(err, ErrForbidden) {
		t.Errorf("an account that is not there: %v", err)
	}
}

// A listener that just started gets every event still kept (since < 0);
// one that names an event, those after it; 0, only new ones.
func TestTheHubKeepsEventsForThoseWhoStartLate(t *testing.T) {
	h := NewHub()
	h.Publish(Event{Kind: EvPush, Repo: "a"})
	h.Publish(Event{Kind: EvPush, Repo: "b"})
	_, all, stop := h.Subscribe(-1)
	stop()
	_, after, stop2 := h.Subscribe(all[0].ID)
	stop2()
	_, none, stop3 := h.Subscribe(0)
	stop3()
	if len(all) != 2 || len(after) != 1 || after[0].Repo != "b" || len(none) != 0 {
		t.Errorf("all %v, after the first %v, new only %v", all, after, none)
	}
}

// A runner asks for a build once: a commit built long ago, with more than
// a page of builds since, is not built again (review finding 19).
func TestABuildIsStartedOnce(t *testing.T) {
	ts := newServer(t)
	sha := strings.Repeat("a", 40)
	first, err := ts.c.StartBuild(ctx, "todo", "app", BuildIn{SHA: sha, Branch: "main", Once: true})
	if err != nil || first.Existing {
		t.Fatalf("%v %+v", err, first)
	}
	if err := ts.c.EditBuild(ctx, first.ID, BuildEdit{State: Success}); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if _, err := ts.c.StartBuild(ctx, "todo", "app", BuildIn{SHA: fmt.Sprintf("%040x", i+1), Branch: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	again, err := ts.c.StartBuild(ctx, "todo", "app", BuildIn{SHA: sha, Branch: "main", Once: true})
	if err != nil || !again.Existing || again.ID != first.ID {
		t.Errorf("built again: %v %+v", err, again)
	}
}

// A change closed at A, its branch pushed on to B, then reopened: it shows
// and merges B, and a merge of what was approved at A is refused (review
// finding 22).
func TestAReopenedChangeIsOfItsBranchNow(t *testing.T) {
	ts := newServer(t)
	alice := ts.c.As("alice")
	a, err := alice.Commit(ctx, "todo", "app", CommitIn{Branch: "main", NewBranch: "fix", Message: "A", Files: []FileChange{file("a.txt", "A\n")}})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := alice.OpenChange(ctx, "todo", "app", ChangeIn{Title: "Fix", Head: "fix", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CloseChange(ctx, "todo", "app", ch.Number); err != nil {
		t.Fatal(err)
	}
	b, err := alice.Commit(ctx, "todo", "app", CommitIn{Branch: "fix", Message: "B", Files: []FileChange{file("b.txt", "B\n")}})
	if err != nil {
		t.Fatal(err)
	}
	open := Open
	re, err := alice.EditChange(ctx, "todo", "app", ch.Number, ChangeEdit{State: &open})
	if err != nil || re.HeadSHA != b.SHA {
		t.Fatalf("reopened at %s, want B %s (A %s): %v", re.HeadSHA, b.SHA, a.SHA, err)
	}
	_, err = alice.Merge(ctx, "todo", "app", ch.Number, MergeIn{Head: a.SHA})
	wantErr(t, err, ErrConflict, "merging what was approved at A")
	if _, err := alice.Merge(ctx, "todo", "app", ch.Number, MergeIn{Head: b.SHA}); err != nil {
		t.Fatal(err)
	}
	if got, err := alice.Read(ctx, "todo", "app", "b.txt", "main"); err != nil || string(got) != "B\n" {
		t.Errorf("main lacks B's edit: %q %v", got, err)
	}
}

// TestTheFirstCommitOfAnEmptyRepo: main is protected within a minute of the
// repo being made, and an empty repo has nothing to propose a change to: a
// writer makes its first commit, by the API or a push; the second is a change.
func TestTheFirstCommitOfAnEmptyRepo(t *testing.T) {
	ts := newServer(t)
	rules := []Rule{{Branch: "main", Approvals: 1}}
	for _, n := range []string{"api", "pushed"} {
		if _, err := ts.c.PutRepo(ctx, "todo", n, RepoIn{Private: ptr(true), Rules: &rules}); err != nil {
			t.Fatal(err)
		}
	}
	first := CommitIn{Message: "Start", Files: []FileChange{file("README.md", "hello\n")}}
	_, err := ts.c.As("carol").Commit(ctx, "todo", "api", first)
	if err == nil {
		t.Fatal("carol, not of the unit, made the first commit")
	}
	bob := ts.c.As("bob")
	if _, err := bob.Commit(ctx, "todo", "api", first); err != nil {
		t.Fatalf("bob's first commit: %v", err)
	}
	_, err = bob.Commit(ctx, "todo", "api", CommitIn{Message: "More", Files: []FileChange{file("b", "2")}})
	wantErr(t, err, ErrForbidden, "a second commit to protected main")

	tok, err := bob.MakeToken(ctx, "bob", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(ts.http.URL)
	u.User = url.UserPassword("bob", tok.Secret)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	for i, want := range []bool{true, false} {
		git(t, work, "commit", "-q", "--allow-empty", "-m", fmt.Sprint(i))
		out, err := git(t, work, "push", "-q", u.String()+"/todo/pushed.git", "HEAD:main")
		if (err == nil) != want {
			t.Fatalf("push %d: %v %s", i, err, out)
		}
	}
}
