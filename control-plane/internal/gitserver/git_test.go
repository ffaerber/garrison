package gitserver

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

var ctx = context.Background()

func newBare(t *testing.T) *Bare {
	t.Helper()
	b := &Bare{Dir: filepath.Join(t.TempDir(), "r.git")}
	if err := b.Init(ctx); err != nil {
		t.Fatal(err)
	}
	return b
}

func commit(t *testing.T, b *Bare, parent string, files ...FileChange) string {
	t.Helper()
	c, err := b.Commit(ctx, parent, files, nil, "change", Ident{Name: "alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func file(path, content string) FileChange { return FileChange{Path: path, Content: []byte(content)} }

func TestCommitReadList(t *testing.T) {
	b := newBare(t)
	c1 := commit(t, b, "", file("README.md", "hi\n"), file("stacks/todo.yaml", "a: 1\n"))
	if err := b.SetRef(ctx, "refs/heads/main", c1, ""); err != nil {
		t.Fatal(err)
	}
	if sha, _ := b.Resolve(ctx, "main"); sha != c1 {
		t.Fatalf("main is %s, want %s", sha, c1)
	}
	got, err := b.Read(ctx, "main", "stacks/todo.yaml")
	if err != nil || string(got) != "a: 1\n" {
		t.Fatalf("read: %q %v", got, err)
	}
	if _, err := b.Read(ctx, c1, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	root, _ := b.List(ctx, c1, "")
	if len(root) != 2 || root[0].Name != "README.md" || root[1].Type != "dir" {
		t.Fatalf("root: %+v", root)
	}
	dir, _ := b.List(ctx, c1, "stacks")
	if len(dir) != 1 || dir[0].Path != "stacks/todo.yaml" {
		t.Fatalf("stacks: %+v", dir)
	}
	// A second commit removes one file and changes nothing else: the same
	// tree again is refused.
	c2 := commit(t, b, c1, FileChange{Path: "README.md", Delete: true})
	if _, err := b.Commit(ctx, c2, []FileChange{file("stacks/todo.yaml", "a: 1\n")}, nil, "same", Ident{Name: "a"}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an empty commit: %v", err)
	}
	// Moving main from the wrong commit fails.
	if err := b.SetRef(ctx, "refs/heads/main", c2, c2); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale move: %v", err)
	}
	log, _ := b.Log(ctx, c2, "", 10)
	if len(log) != 2 || log[0].SHA != c2 || log[1].Author != "alice" {
		t.Fatalf("log: %+v", log)
	}
	for _, p := range []string{"../x", "/etc/passwd", "a//b", ".git/config", ""} {
		if _, err := b.Commit(ctx, c2, []FileChange{file(p, "x")}, nil, "m", Ident{Name: "a"}, false); !errors.Is(err, ErrInvalid) {
			t.Errorf("path %q accepted: %v", p, err)
		}
	}
}

func TestMergeDiffFiles(t *testing.T) {
	b := newBare(t)
	base := commit(t, b, "", file("a.txt", "one\ntwo\n"), file("b.txt", "b\n"))
	left := commit(t, b, base, file("a.txt", "one\nTWO\n"))
	right := commit(t, b, base, file("c.txt", "new\n"), FileChange{Path: "b.txt", Delete: true})
	m, err := b.Merge(ctx, left, right, "Merge", Ident{Name: "bob"})
	if err != nil || m == "" {
		t.Fatalf("merge: %s %v", m, err)
	}
	files, _ := b.Tree(ctx, m)
	var names []string
	for _, f := range files {
		names = append(names, f.Path)
	}
	if strings.Join(names, ",") != "a.txt,c.txt" {
		t.Fatalf("merged tree: %v", names)
	}
	// Merging what is in already makes nothing.
	if again, err := b.Merge(ctx, m, right, "Merge", Ident{Name: "bob"}); err != nil || again != "" {
		t.Fatalf("merge again: %q %v", again, err)
	}
	// Both change the same line: a conflict, naming the file.
	other := commit(t, b, base, file("a.txt", "one\n2\n"))
	if _, err := b.Merge(ctx, left, other, "Merge", Ident{Name: "bob"}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("conflict: %v", err)
	}
	diff, _ := b.Diff(ctx, left, right)
	if !strings.Contains(string(diff), "+new") || strings.Contains(string(diff), "TWO") {
		t.Fatalf("diff:\n%s", diff)
	}
	changed, _ := b.Files(ctx, base, right)
	if len(changed) != 2 || changed[0].Path != "b.txt" || changed[0].Status != "deleted" || changed[1].Status != "added" || changed[1].Additions != 1 {
		t.Fatalf("files: %+v", changed)
	}
	// A patch applies on top.
	p := []byte("--- a/c.txt\n+++ b/c.txt\n@@ -1 +1,2 @@\n new\n+more\n")
	pc, err := b.Commit(ctx, right, nil, p, "patch", Ident{Name: "a"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Read(ctx, pc, "c.txt"); string(got) != "new\nmore\n" {
		t.Fatalf("patched: %q", got)
	}
	if _, err := b.Commit(ctx, base, nil, p, "patch", Ident{Name: "a"}, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("a patch that does not apply: %v", err)
	}
}
