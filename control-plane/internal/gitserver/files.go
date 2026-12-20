package gitserver

import (
	"context"
	"fmt"
	"log"
	"path"
	"strings"
)

// FilesContext is the check the server posts on every pushed commit: its
// YAML and JSON files parse, and Garrison's own files are what their
// readers take (package filecheck, which Server.CheckFiles runs). A change
// whose head failed it cannot be merged, whatever its branch's rule; only
// the server sets it.
const FilesContext = "garrison/files"

// maxChecked is how many files of a push are checked at most; the rest
// pass. A push of more is an import, checked again as its files change.
const maxChecked = 2000

// checkedExt are the files the check reads: configuration, not code.
var checkedExt = map[string]bool{".yaml": true, ".yml": true, ".json": true}

// checkFiles posts FilesContext on sha, the new head of branch in r, which
// was at old ("" for a new branch). It checks the files the branch changes
// since it left main, or since old on main itself; a branch of a repo
// without main, all of its files. So a file broken by an earlier push of
// the same branch is still found.
func (s *Server) checkFiles(ctx context.Context, c *Caller, r *Repo, branch, old, sha string) {
	if s.CheckFiles == nil {
		return
	}
	b := s.bare(r)
	var paths []string
	base := ""
	switch main, _ := b.Branch(ctx, "main"); {
	case branch == "main" && old != "":
		base = old
	case branch != "main" && main != "":
		base = main
	}
	if base != "" {
		changed, err := b.Files(ctx, base, sha)
		if err != nil {
			log.Printf("git: %s: files of %s: %v", r.Full(), sha, err)
			return
		}
		for _, f := range changed {
			if f.Status != "deleted" {
				paths = append(paths, f.Path)
			}
		}
	} else {
		entries, err := b.Tree(ctx, sha)
		if err != nil {
			log.Printf("git: %s: files of %s: %v", r.Full(), sha, err)
			return
		}
		for _, e := range entries {
			if e.Type == "file" {
				paths = append(paths, e.Path)
			}
		}
	}
	files := map[string][]byte{}
	for _, p := range paths {
		if !checkedExt[path.Ext(p)] || len(files) >= maxChecked {
			continue
		}
		data, err := b.Read(ctx, sha, p)
		if err != nil {
			log.Printf("git: %s: %s at %s: %v", r.Full(), p, sha, err)
			continue
		}
		files[p] = data
	}
	problems := s.CheckFiles(r.Unit, r.Name, files)
	ck := &Check{Context: FilesContext, State: Success, By: s.Platform}
	switch n := len(files); {
	case len(problems) > 0:
		ck.State, ck.Description = Failure, clip(strings.Join(problems, "; "), 1000)
	case n == 1:
		ck.Description = "1 file checked"
	default:
		ck.Description = fmt.Sprintf("%d files checked", n)
	}
	if err := s.Store.Update(func(tx *Tx) error { return tx.PutCheck(r.ID, sha, ck) }); err != nil {
		log.Printf("git: %s: %s on %s: %v", r.Full(), FilesContext, sha, err)
		return
	}
	s.Events.Publish(Event{Kind: EvCheck, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Branch: branch, After: sha,
		Context: FilesContext, State: ck.State, Body: ck.Description})
}

// clip shortens s to at most n bytes, on a rune.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
