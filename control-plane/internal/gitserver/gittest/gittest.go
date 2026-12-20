// Package gittest runs a Git server in a test, in-process, with helpers to
// set up its units, repos, files and changes, and to read what the code
// under test did to them.
package gittest

import (
	"context"
	"errors"
	"maps"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/filecheck"
	"garrison/control-plane/internal/gitserver"
)

// Key is the test server's service key.
const Key = "test-key"

// Platform is the test server's own account, as ADMIN_USER names it.
const Platform = "admin"

// Env is a running Git server.
type Env struct {
	t      testing.TB
	Server *gitserver.Server
	URL    string
	// Git is the platform's client; Git.As(name) acts as an account.
	Git *gitserver.Client

	mu     sync.Mutex
	events []gitserver.Event
}

// New starts a server, which stops when the test ends.
func New(t testing.TB) *Env {
	t.Helper()
	dir := t.TempDir()
	st, err := gitserver.OpenStore(filepath.Join(dir, "garrison.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &gitserver.Server{Store: st, Root: filepath.Join(dir, "repos"), ServiceKey: Key, Platform: Platform, CheckFiles: filecheck.Check}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	s.URL = hs.URL
	e := &Env{t: t, Server: s, URL: hs.URL, Git: &gitserver.Client{URL: hs.URL, ServiceKey: Key}}
	ch, _, stop := s.Events.Subscribe(0)
	t.Cleanup(stop)
	go func() {
		for ev := range ch {
			e.mu.Lock()
			e.events = append(e.events, ev)
			e.mu.Unlock()
		}
	}()
	return e
}

var ctx = context.Background()

func (e *Env) check(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// Person makes a person's account; root makes them a root admin.
func (e *Env) Person(name string, root bool) {
	e.t.Helper()
	_, err := e.Git.PutAccount(ctx, name, gitserver.AccountIn{Kind: gitserver.KindPerson, Email: name + "@example.com", Root: root})
	e.check(err)
}

// Unit makes a unit with its admins and members, each a person's account.
func (e *Env) Unit(name string, admins, members []string) {
	e.t.Helper()
	for _, p := range append(slices.Clone(admins), members...) {
		if _, err := e.Git.Account(ctx, p); errors.Is(err, gitserver.ErrNotFound) {
			e.Person(p, false)
		}
	}
	_, err := e.Git.PutUnit(ctx, name, gitserver.UnitIn{Admins: admins, Members: members})
	e.check(err)
}

// Repo makes a repo of unit, its unit too if missing, with files on main
// in one commit (none: the repo stays empty).
func (e *Env) Repo(unit, name string, files map[string]string) {
	e.t.Helper()
	if _, err := e.Git.Unit(ctx, unit); errors.Is(err, gitserver.ErrNotFound) {
		e.Unit(unit, nil, nil)
	}
	_, err := e.Git.PutRepo(ctx, unit, name, gitserver.RepoIn{})
	e.check(err)
	if len(files) > 0 {
		e.Write(unit, name, "main", "Start", files)
	}
}

// Write commits files on branch ("" content deletes a file) and returns
// the commit. A missing branch is made from main.
func (e *Env) Write(unit, repo, branch, message string, files map[string]string) string {
	e.t.Helper()
	in := gitserver.CommitIn{Branch: branch, Message: message}
	if branch != "main" {
		bs, err := e.Git.Branches(ctx, unit, repo)
		e.check(err)
		if !slices.ContainsFunc(bs, func(b gitserver.BranchOut) bool { return b.Name == branch }) && len(bs) > 0 {
			in.Branch, in.NewBranch = "main", branch
		}
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if files[p] == "" {
			in.Files = append(in.Files, gitserver.FileChange{Path: p, Delete: true})
		} else {
			in.Files = append(in.Files, gitserver.FileChange{Path: p, Content: []byte(files[p])})
		}
	}
	out, err := e.Git.Commit(ctx, unit, repo, in)
	e.check(err)
	return out.SHA
}

// Change commits files on head, made from main, and opens a change of it
// into main as account by (a person's, or "" for the platform).
func (e *Env) Change(by, unit, repo, head, title, body string, files map[string]string) *gitserver.ChangeOut {
	e.t.Helper()
	e.Write(unit, repo, head, title, files)
	c := e.Git
	if by != "" {
		c = e.Git.As(by)
	}
	ch, err := c.OpenChange(ctx, unit, repo, gitserver.ChangeIn{Title: title, Body: body, Head: head, Base: "main"})
	e.check(err)
	return ch
}

// Read is a file of a repo at ref, "" if it is not there.
func (e *Env) Read(unit, repo, path, ref string) string {
	e.t.Helper()
	data, err := e.Git.Read(ctx, unit, repo, path, ref)
	if errors.Is(err, gitserver.ErrNotFound) {
		return ""
	}
	e.check(err)
	return string(data)
}

// Get is a change of a repo.
func (e *Env) Get(unit, repo string, n int64) *gitserver.ChangeOut {
	e.t.Helper()
	ch, err := e.Git.Change(ctx, unit, repo, n)
	e.check(err)
	return ch
}

// Changes are a repo's changes in state (open, closed, merged, all).
func (e *Env) Changes(unit, repo, state string) []gitserver.ChangeOut {
	e.t.Helper()
	chs, err := e.Git.Changes(ctx, unit, repo, gitserver.ChangeQuery{State: state})
	e.check(err)
	return chs
}

// Events are the events of kind (all for ""), waiting a moment for any.
func (e *Env) Events(kind string) []gitserver.Event {
	deadline := time.Now().Add(time.Second)
	for {
		e.mu.Lock()
		var out []gitserver.Event
		for _, ev := range e.events {
			if kind == "" || ev.Kind == kind {
				out = append(out, ev)
			}
		}
		e.mu.Unlock()
		if len(out) > 0 || time.Now().After(deadline) {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
}
