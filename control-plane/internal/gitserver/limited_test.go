package gitserver

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A program with a limited token reads its repos and proposes, and that is
// all: every other way in is closed to it.
func TestAProgramOnlyProposes(t *testing.T) {
	ts := newServer(t)
	ts.built(t, 0)
	alice := ts.c.As("alice")
	for _, name := range []string{"other", "secret"} {
		if _, err := alice.PutRepo(ctx, "todo", name, RepoIn{Private: ptr(true)}); err != nil {
			t.Fatal(err)
		}
		if _, err := alice.Commit(ctx, "todo", name, CommitIn{Message: "Start", Files: []FileChange{file("README.md", "x")}}); err != nil {
			t.Fatal(err)
		}
	}
	tok, err := alice.MakeTokenIn(ctx, "alice", TokenIn{Name: "claude", Days: 30, Repos: []string{"todo/app"}})
	if err != nil || tok.Expires == nil || len(tok.Repos) != 1 {
		t.Fatalf("%+v %v", tok, err)
	}
	u, _ := url.Parse(ts.http.URL)
	u.User = url.UserPassword("alice", tok.Secret)
	dir := t.TempDir()
	if out, err := git(t, dir, "clone", "-q", u.String()+"/todo/app.git", "app"); err != nil {
		t.Fatalf("its repo: %v\n%s", err, out)
	}
	if out, err := git(t, dir, "clone", "-q", u.String()+"/todo/other.git", "other"); err == nil {
		t.Fatalf("another repo: %s", out)
	}
	p := &pusher{t, filepath.Join(dir, "app")}
	p.commit("a.txt", "1", "By a program")
	for _, to := range []string{"main", "feature", "dev", "refs/tags/v1", "change/alice-1"} {
		if out, err := p.push(to); err == nil || !strings.Contains(out, "only proposes") && !strings.Contains(out, "protected") {
			t.Errorf("it pushes %s: %v\n%s", to, err, out)
		}
	}
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "change #1: someone who may merge") {
		t.Fatalf("proposing: %v\n%s", err, out)
	}
	ts.autos.Wait()
	ch := ts.change(t, 1)
	if ch.State != Open || ch.Auto != nil || ch.Via != "claude" || ch.Author != "alice" || !ch.Outside {
		t.Fatalf("%+v", ch.Change)
	}
	// alice has it merged when green; what the program adds then is not in
	// her word.
	ts.Builds = func([]byte, string, []string) (bool, error) { return true, nil }
	p.commit(BuildFile, allBuild, "A build")
	p.push("refs/for/main")
	if _, err := alice.EditChange(ctx, "todo", "app", 1, ChangeEdit{Auto: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	p.commit("b.txt", "2", "And more")
	if out, err := p.push("refs/for/main"); err != nil || !strings.Contains(out, "change #1") {
		t.Fatalf("more: %v\n%s", err, out)
	}
	ts.autos.Wait()
	if ch = ts.change(t, 1); ch.Auto != nil || ch.State != Open {
		t.Error("alice's word holds for commits she has not seen")
	}
	// alice's own push does not go on the program's change, nor its on hers.
	mine := ts.clone(t, "alice")
	git(t, mine.dir, "fetch", "-q", "origin", ch.Head)
	git(t, mine.dir, "reset", "-q", "--hard", "FETCH_HEAD")
	mine.commit("c.txt", "3", "Mine")
	if out, _ := mine.push("refs/for/main"); !strings.Contains(out, "change #2") {
		t.Errorf("alice's own: %s", out)
	}

	// The API: it reads its repo and that repo's builds.
	ask := func(method, path, body string) int {
		t.Helper()
		r, _ := http.NewRequest(method, ts.http.URL+path, strings.NewReader(body))
		r.SetBasicAuth("alice", tok.Secret)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	b, err := ts.c.StartBuild(ctx, "todo", "app", BuildIn{SHA: ch.HeadSHA, Branch: ch.Head})
	if err != nil {
		t.Fatal(err)
	}
	head, _ := ts.c.Branches(ctx, "todo", "other")
	b2, err := ts.c.StartBuild(ctx, "todo", "other", BuildIn{SHA: head[0].SHA, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/v1/repos/todo/app/changes/1":                        200,
		"/v1/repos/todo/app/builds":                           200,
		"/v1/builds/" + strconv.FormatInt(b.ID, 10) + "/log":  200,
		"/v1/builds/" + strconv.FormatInt(b2.ID, 10) + "/log": 404,
		"/v1/repos/todo/other":                                404,
		"/v1/repos/todo/other/files/README.md?ref=main":       404,
		"/v1/accounts":              403,
		"/v1/accounts/alice/tokens": 403,
		"/v1/units":                 403,
		"/v1/changes":               403,
		"/v1/events":                403,
		"/registry/token?service=x&scope=repository:todo/app:pull,push": 401,
	} {
		if got := ask("GET", path, ""); got != want {
			t.Errorf("GET %s: %d, not %d", path, got, want)
		}
	}
	for _, c := range [][3]string{
		{"POST", "/v1/accounts/alice/tokens", `{"name":"more"}`},
		{"POST", "/v1/repos/todo/app/changes/1/merge", `{}`},
		{"POST", "/v1/repos/todo/app/changes/1/reviews", `{"state":"approved"}`},
		{"PATCH", "/v1/repos/todo/app/changes/1", `{"auto":true}`},
		{"POST", "/v1/repos/todo/app/commits", `{"branch":"dev","message":"x"}`},
		{"PUT", "/v1/repos/todo/app", `{"private":false}`},
		{"DELETE", "/v1/repos/todo/app", ``},
		{"POST", "/v1/repos/todo/app/branches", `{"name":"x","from":"main"}`},
	} {
		if got := ask(c[0], c[1], c[2]); got != 403 {
			t.Errorf("%s %s: %d", c[0], c[1], got)
		}
	}
	// alice leaves the unit, and her program with her.
	if _, err := ts.c.PutUnit(ctx, "todo", UnitIn{Admins: []string{"bob"}, Members: []string{}}); err != nil {
		t.Fatal(err)
	}
	if got := ask("GET", "/v1/repos/todo/app/changes/1", ""); got != 404 {
		t.Errorf("after she left: %d", got)
	}
}

func TestATokenEnds(t *testing.T) {
	ts := newServer(t)
	alice := ts.c.As("alice")
	for _, in := range []TokenIn{
		{Name: "x", Repos: []string{"todo/app"}}, {Name: "x", Days: -1}, {Name: "x", Days: 1000},
		{Name: "x", Days: 5, Repos: []string{"todo/none"}}, {Name: "x", Days: 5, Repos: []string{"app"}},
	} {
		_, err := alice.MakeTokenIn(ctx, "alice", in)
		wantErr(t, err, ErrInvalid, "a token")
	}
	_, err := ts.c.As("carol").MakeTokenIn(ctx, "carol", TokenIn{Name: "x", Days: 5, Repos: []string{"todo/app"}})
	wantErr(t, err, ErrInvalid, "carol, who may not write there")
	tok, err := alice.MakeTokenIn(ctx, "alice", TokenIn{Name: "x", Days: 5})
	if err != nil {
		t.Fatal(err)
	}
	mine := &Client{URL: ts.http.URL, ServiceKey: tok.Secret}
	if _, err := mine.Repo(ctx, "todo", "app"); err != nil {
		t.Fatalf("while it lasts: %v", err)
	}
	if err := ts.Store.Update(func(tx *Tx) error {
		v, err := tx.TokenByHash(HashToken(tok.Secret))
		if err != nil {
			return err
		}
		past := time.Now().Add(-time.Second)
		v.Expires = &past
		return tx.PutToken(v)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mine.Repo(ctx, "todo", "app"); err == nil {
		t.Error("it works after its end")
	}
}
