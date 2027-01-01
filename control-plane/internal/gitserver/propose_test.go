package gitserver

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pusher is a clone of todo/app in which who pushes with a token of theirs.
type pusher struct {
	t   *testing.T
	dir string
}

func (ts *testServer) clone(t *testing.T, who string) *pusher {
	t.Helper()
	tok, err := ts.c.MakeToken(ctx, who, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(ts.http.URL)
	u.User = url.UserPassword(who, tok.Secret)
	dir := t.TempDir()
	if out, err := git(t, dir, "clone", "-q", u.String()+"/todo/app.git", "app"); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	return &pusher{t, filepath.Join(dir, "app")}
}

func (p *pusher) commit(name, content, message string) {
	p.t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(p.dir, name)), 0o755)
	os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644)
	git(p.t, p.dir, "add", ".")
	if out, err := git(p.t, p.dir, "commit", "-qm", message); err != nil {
		p.t.Fatalf("commit: %v\n%s", err, out)
	}
}

func (p *pusher) push(to string) (string, error) {
	return git(p.t, p.dir, "push", "origin", "HEAD:"+to)
}

// built is the rule of every unit's apps, with approvals.
func (ts *testServer) built(t *testing.T, approvals int) {
	t.Helper()
	ts.Builds = func(data []byte, branch string, files []string) (bool, error) {
		if strings.Contains(string(data), "broken") {
			return false, errors.New("broken file")
		}
		return strings.Contains(string(data), "all"), nil
	}
	rules := []Rule{{Branch: "main", Push: []string{"garrison"}, Approvals: approvals, Approvers: []string{"admins", "members"}, Build: true, Rejections: true, DismissStale: true}}
	if _, err := ts.c.PutRepo(ctx, "todo", "app", RepoIn{Rules: &rules}); err != nil {
		t.Fatal(err)
	}
}

func (ts *testServer) change(t *testing.T, n int64) *ChangeOut {
	t.Helper()
	ch, err := ts.c.Change(ctx, "todo", "app", n)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func (ts *testServer) check(t *testing.T, sha, state string) {
	t.Helper()
	if err := ts.c.SetCheck(ctx, "todo", "app", sha, CheckIn{Context: BuildContext, State: state}); err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
}

const allBuild = "# all\n"

func TestAPushProposesAndMergesWhenGreen(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	p := ts.clone(t, "alice")
	p.commit(BuildFile, allBuild, "Say hello\n\nTo everyone.")
	out, err := p.push("main")
	if err == nil || !strings.Contains(out, "git push origin HEAD:refs/for/main") {
		t.Fatalf("a push to main: %v\n%s", err, out)
	}
	out, err = p.push("refs/for/main")
	if err != nil || !strings.Contains(out, "change #1") || !strings.Contains(out, "/todo/app/changes/1") || !strings.Contains(out, "by itself as soon as its build passed") {
		t.Fatalf("the proposal: %v\n%s", err, out)
	}
	ts.autos.Wait()
	ch := ts.change(t, 1)
	if ch.State != Open || ch.Auto == nil || ch.Auto.By != "alice" || ch.Author != "alice" || ch.Title != "Say hello" || ch.Body != "To everyone." || !strings.HasPrefix(ch.Head, "change/alice-") {
		t.Fatalf("%+v", ch)
	}
	if len(ch.Status.Why) != 1 || ch.Status.Why[0] != NotEnded {
		t.Fatalf("why: %v", ch.Status.Why)
	}
	if out, _ := git(t, p.dir, "ls-remote", "origin"); strings.Contains(out, "refs/for") {
		t.Errorf("the ref stays: %s", out)
	}
	_, err = ts.c.As("alice").Merge(ctx, "todo", "app", 1, MergeIn{})
	if !errors.Is(err, ErrConflict) || !strings.HasSuffix(err.Error(), "cannot be merged: "+NotEnded) {
		t.Errorf("merged before its build: %v", err)
	}
	// More commits go on the same change; what was built before is not what
	// is merged.
	first := ch.HeadSHA
	p.commit("x.txt", "1", "More")
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "change #1") {
		t.Fatalf("again: %v\n%s", err, out)
	}
	ts.check(t, first, Success)
	ch = ts.change(t, 1)
	if ch.State != Open || ch.HeadSHA == first {
		t.Fatalf("after the old commit's build: %+v", ch)
	}
	ts.check(t, ch.HeadSHA, Failure)
	if ch = ts.change(t, 1); ch.State != Open || !strings.Contains(strings.Join(ch.Status.Why, ";"), "its build failed") {
		t.Fatalf("red: %s %v", ch.State, ch.Status.Why)
	}
	ts.check(t, ch.HeadSHA, Success)
	if ch = ts.change(t, 1); ch.State != Merged || ch.Merged.By != "alice" {
		t.Fatalf("green: %+v", ch.Change)
	}
	if got := ts.events(EvChangeMerged); len(got) != 1 || got[0].Actor != "alice" {
		t.Errorf("events: %+v", got)
	}
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "nothing to propose") {
		t.Errorf("what is there already: %v\n%s", err, out)
	}
}

func TestWhatHasNoBuildIsMergedAtOnce(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	p := ts.clone(t, "bob")
	p.commit("notes.md", "hi", "A note")
	if out, err := p.push("refs/for/main"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ts.autos.Wait()
	if ch := ts.change(t, 1); ch.State != Merged || ch.Merged.By != "bob" {
		t.Fatalf("%+v", ch)
	}
}

func TestAProposalStillNeedsItsApproval(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 1)
	p := ts.clone(t, "bob")
	p.commit("notes.md", "hi", "A note")
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "and it is approved") {
		t.Fatalf("%v\n%s", err, out)
	}
	ts.autos.Wait()
	ch := ts.change(t, 1)
	if ch.State != Open {
		t.Fatal("merged without an approval")
	}
	if _, err := ts.c.As("alice").Review(ctx, "todo", "app", 1, ReviewIn{State: Approved, Commit: ch.HeadSHA}); err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
	if ch := ts.change(t, 1); ch.State != Merged {
		t.Fatalf("approved: %v", ch.Status.Why)
	}
}

// Nobody gets something merged in another's name, or by their own word that
// it passed.
func TestWhoHasItMerged(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	p := ts.clone(t, "alice")
	p.commit(BuildFile, allBuild, "Hello")
	p.push("refs/for/main")
	ts.autos.Wait()
	ch := ts.change(t, 1)
	wantErr(t, ts.c.As("alice").SetCheck(ctx, "todo", "app", ch.HeadSHA, CheckIn{Context: BuildContext, State: Success}), ErrForbidden, "alice says it passed")
	if _, err := ts.c.As("bob").Commit(ctx, "todo", "app", CommitIn{Branch: ch.Head, Message: "Mine too", Files: []FileChange{file("evil.txt", "x")}}); err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
	if ch = ts.change(t, 1); ch.Auto != nil {
		t.Fatal("alice still has bob's commit merged")
	}
	ts.check(t, ch.HeadSHA, Success)
	if ch = ts.change(t, 1); ch.State != Open {
		t.Fatal("merged what alice has not seen")
	}
	_, err := ts.c.As("carol").EditChange(ctx, "todo", "app", 1, ChangeEdit{Auto: ptr(true)})
	wantErr(t, err, ErrNotFound, "carol has it merged")
	if _, err := ts.c.PutAccount(ctx, "robot", AccountIn{Kind: KindAgent}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.c.PutUnit(ctx, "todo", UnitIn{Admins: []string{"alice"}, Members: []string{"bob", "robot"}}); err != nil {
		t.Fatal(err)
	}
	_, err = ts.c.As("robot").EditChange(ctx, "todo", "app", 1, ChangeEdit{Auto: ptr(true)})
	wantErr(t, err, ErrForbidden, "an agent has it merged past the gateway")
	if _, err := ts.c.As("bob").EditChange(ctx, "todo", "app", 1, ChangeEdit{Auto: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
	if ch = ts.change(t, 1); ch.State != Merged || ch.Merged.By != "bob" {
		t.Fatalf("%+v", ch.Change)
	}
}

func TestWhereNothingIsProposed(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	p := ts.clone(t, "alice")
	p.commit("a", "b", "c")
	for _, to := range []string{"refs/for/nowhere", "refs/for/", "refs/for/../main", "refs/else/main"} {
		if out, err := p.push(to); err == nil {
			t.Errorf("%s is taken: %s", to, out)
		}
	}
	if cs, err := ts.c.Changes(ctx, "todo", "app", ChangeQuery{State: "all"}); err != nil || len(cs) != 0 {
		t.Errorf("changes: %v %v", cs, err)
	}
	p.commit(BuildFile, "broken", "A bad build file")
	p.push("refs/for/main")
	ts.autos.Wait()
	if ch := ts.change(t, 1); ch.State != Open || !strings.Contains(strings.Join(ch.Status.Why, ";"), "cannot start: broken file") {
		t.Errorf("%s %v", ch.State, ch.Status.Why)
	}
}

// What a change waited for came as the server stopped: it is merged at the
// next start.
func TestAWaitingChangeOutlivesARestart(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	p := ts.clone(t, "alice")
	p.commit(BuildFile, allBuild, "Hello")
	p.push("refs/for/main")
	ts.autos.Wait()
	ch := ts.change(t, 1)
	repo, _ := ts.c.Repo(ctx, "todo", "app")
	if err := ts.Store.Update(func(tx *Tx) error {
		return tx.PutCheck(repo.ID, ch.HeadSHA, &Check{Context: BuildContext, State: Success})
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if ts.change(t, 1).State != Open {
		t.Fatal("merged with nothing to say so")
	}
	ts.Handler()
	ts.autos.Wait()
	if ts.change(t, 1).State != Merged {
		t.Fatal("still waiting")
	}
}

// What was pushed from outside waits for an agent's reading, what the
// control plane made does not, and a person decides over what it found.
func TestWhatCameFromOutsideIsRead(t *testing.T) {
	ts := newServer(t)
	rules := []Rule{{Branch: "main", Build: true, Review: true, Rejections: true}}
	if _, err := ts.c.PutRepo(ctx, "todo", "app", RepoIn{Rules: &rules}); err != nil {
		t.Fatal(err)
	}
	p := ts.clone(t, "alice")
	p.commit("a.txt", "1", "One")
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "an agent read it") {
		t.Fatalf("%v\n%s", err, out)
	}
	ts.autos.Wait()
	ch := ts.change(t, 1)
	if ch.State != Open || !ch.Outside {
		t.Fatalf("unread: %+v", ch.Change)
	}
	review := func(sha, state string) {
		t.Helper()
		if err := ts.c.SetCheck(ctx, "todo", "app", sha, CheckIn{Context: ReviewContext, State: state}); err != nil {
			t.Fatal(err)
		}
		ts.autos.Wait()
	}
	review(ch.HeadSHA, Failure)
	if ts.change(t, 1).State != Open {
		t.Fatal("merged though something serious is in it")
	}
	// A repair is read anew.
	p.commit("a.txt", "2", "Two")
	p.push("refs/for/main")
	ts.autos.Wait()
	if ch = ts.change(t, 1); ch.State != Open {
		t.Fatal("the repair was merged unread")
	}
	review(ch.HeadSHA, Success)
	if ts.change(t, 1).State != Merged {
		t.Fatal("read and fine, and still open")
	}
	// A person merges what the review held.
	git(t, p.dir, "fetch", "-q", "origin")
	git(t, p.dir, "reset", "-q", "--hard", "origin/main")
	p.commit("b.txt", "1", "Three")
	p.push("refs/for/main")
	ts.autos.Wait()
	review(ts.change(t, 2).HeadSHA, Failure)
	if _, err := ts.c.As("alice").Merge(ctx, "todo", "app", 2, MergeIn{}); err != nil {
		t.Fatalf("alice decides: %v", err)
	}
	// The same while its build runs: her word counts for this commit alone.
	ts.Builds = func([]byte, string, []string) (bool, error) { return true, nil }
	git(t, p.dir, "fetch", "-q", "origin")
	git(t, p.dir, "reset", "-q", "--hard", "origin/main")
	p.commit(BuildFile, allBuild, "A build")
	p.push("refs/for/main")
	ts.autos.Wait()
	review(ts.change(t, 3).HeadSHA, Failure)
	if _, err := ts.c.As("alice").EditChange(ctx, "todo", "app", 3, ChangeEdit{Auto: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	p.commit("e.txt", "1", "Another")
	p.push("refs/for/main")
	ts.autos.Wait()
	review(ts.change(t, 3).HeadSHA, Failure)
	ts.check(t, ts.change(t, 3).HeadSHA, Success)
	if ts.change(t, 3).State != Open {
		t.Fatal("her word held for another commit")
	}
	if _, err := ts.c.As("alice").EditChange(ctx, "todo", "app", 3, ChangeEdit{Auto: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
	if ts.change(t, 3).State != Merged {
		t.Fatal("alice decided, and it is still open")
	}
	ts.Builds = nil
	// Made through the control plane, as agents' changes are.
	if _, err := ts.c.As("alice").Commit(ctx, "todo", "app", CommitIn{Branch: "main", NewBranch: "inside", Message: "In", Files: []FileChange{file("c.txt", "x")}}); err != nil {
		t.Fatal(err)
	}
	in, err := ts.c.As("alice").OpenChange(ctx, "todo", "app", ChangeIn{Title: "In", Head: "inside", Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	ts.autos.Wait()
	if got := ts.change(t, in.Number); got.Outside || got.State != Merged {
		t.Errorf("from inside: %+v", got.Change)
	}
	// Opened in the app, of a branch pushed from outside.
	p.commit("d.txt", "x", "Four")
	if out, err := p.push("mine"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if mine, err := ts.c.As("alice").OpenChange(ctx, "todo", "app", ChangeIn{Title: "Mine", Head: "mine"}); err != nil || !mine.Outside {
		t.Errorf("a branch from outside: %+v %v", mine, err)
	}
}
