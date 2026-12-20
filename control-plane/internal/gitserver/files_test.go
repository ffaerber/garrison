package gitserver

import (
	"strings"
	"testing"
)

// TestEveryPushIsCheckedAndABrokenFileIsNeverMerged: garrison/files on
// each pushed commit, of the files its branch changed since main; a
// change whose head failed it cannot be merged; nobody else sets it.
func TestEveryPushIsCheckedAndABrokenFileIsNeverMerged(t *testing.T) {
	ts := newServer(t)
	var seen []string
	ts.CheckFiles = func(unit, repo string, files map[string][]byte) []string {
		var out []string
		for p, data := range files {
			seen = append(seen, unit+"/"+repo+":"+p)
			if strings.Contains(string(data), "BROKEN") {
				out = append(out, p+": broken")
			}
		}
		return out
	}
	bob := ts.c.As("bob")
	files := func(sha string) Check {
		t.Helper()
		cks, err := bob.Checks(ctx, "todo", "app", sha)
		if err != nil {
			t.Fatal(err)
		}
		for _, ck := range cks {
			if ck.Context == FilesContext {
				return ck
			}
		}
		t.Fatalf("no %s on %s: %+v", FilesContext, sha, cks)
		return Check{}
	}
	one, err := bob.Commit(ctx, "todo", "app", CommitIn{Branch: "main", NewBranch: "fix", Message: "One",
		Files: []FileChange{file("stacks.yaml", "BROKEN"), file("main.go", "package main\n")}})
	if err != nil {
		t.Fatal(err)
	}
	if ck := files(one.SHA); ck.State != Failure || !strings.Contains(ck.Description, "stacks.yaml: broken") || ck.By != "garrison" {
		t.Fatalf("a broken file: %+v", ck)
	}
	if strings.Join(seen, ",") != "todo/app:stacks.yaml" {
		t.Fatalf("checked %v, want only the YAML the branch changed", seen)
	}
	// A later push of the same branch: the broken file is still its change.
	two, _ := bob.Commit(ctx, "todo", "app", CommitIn{Branch: "fix", Message: "Two", Files: []FileChange{file("b.json", "{}")}})
	if ck := files(two.SHA); ck.State != Failure {
		t.Fatalf("the branch still breaks stacks.yaml: %+v", ck)
	}
	ch, err := bob.OpenChange(ctx, "todo", "app", ChangeIn{Title: "Fix", Head: "fix", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status.Mergeable || !strings.Contains(strings.Join(ch.Status.Why, "; "), "garrison/files failed: stacks.yaml: broken") {
		t.Fatalf("a change with a broken file: %+v", ch.Status)
	}
	_, err = bob.Merge(ctx, "todo", "app", ch.Number, MergeIn{})
	wantErr(t, err, ErrConflict, "merging a broken file")
	// Nobody passes it by hand, the platform's account neither.
	wantErr(t, ts.c.As("alice").SetCheck(ctx, "todo", "app", two.SHA, CheckIn{Context: FilesContext, State: Success}), ErrForbidden, "alice sets garrison/files")
	wantErr(t, ts.c.SetCheck(ctx, "todo", "app", two.SHA, CheckIn{Context: FilesContext, State: Success}), ErrForbidden, "the platform sets garrison/files")
	// Fixed: it passes, and the change merges; main's new commit passes too.
	three, _ := bob.Commit(ctx, "todo", "app", CommitIn{Branch: "fix", Message: "Three", Files: []FileChange{file("stacks.yaml", "ok: 1")}})
	if ck := files(three.SHA); ck.State != Success || ck.Description != "2 files checked" {
		t.Fatalf("fixed: %+v", ck)
	}
	merged, err := bob.Merge(ctx, "todo", "app", ch.Number, MergeIn{})
	if err != nil {
		t.Fatal(err)
	}
	if ck := files(merged.Merged.Commit); ck.State != Success {
		t.Fatalf("main after the merge: %+v", ck)
	}
	var failed int
	for _, e := range ts.events(EvCheck) {
		if e.Context == FilesContext && e.State == Failure && e.Branch == "fix" {
			failed++
		}
	}
	if failed != 2 {
		t.Fatalf("%d failures of the branch fix told, want 2", failed)
	}
}
