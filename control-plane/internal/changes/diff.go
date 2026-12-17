package changes

import (
	"strconv"
	"strings"
)

// The diff of a change, file by file, for the app to show beside the
// plain words: Git's unified diff (as the Git server gives a change's), read
// into files, hunks and lines.

// DiffFile is one file of a diff.
type DiffFile struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"` // where a renamed file was
	Status  string `json:"status"`             // added, modified, removed, renamed
	Binary  bool   `json:"binary,omitempty"`   // its contents are not shown
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Hunks   []Hunk `json:"hunks"`
	// Cut: the diff was longer than shown; the rest of this file's lines,
	// and of the files after it, are left out.
	Cut bool `json:"cut,omitempty"`
}

// Hunk is one part of a file that changed, with lines around it.
type Hunk struct {
	Header string `json:"header"` // what Git says the part is in, e.g. a function
	Lines  []Line `json:"lines"`
}

// Line is one line of a hunk: added, removed or the same, with its numbers
// in the old file and the new one (0 where it is not in that file).
type Line struct {
	Kind string `json:"kind"` // add, del, same
	Old  int    `json:"old,omitempty"`
	New  int    `json:"new,omitempty"`
	Text string `json:"text"`
}

// ParseDiff(text, max) reads a unified diff of Git; at most max lines of
// hunks are kept, so a huge change stays readable (and small to send): the
// file where the limit is reached and every later one are marked Cut, with
// their counts still right.
func ParseDiff(text string, max int) []DiffFile {
	files := []DiffFile{}
	var f *DiffFile
	var h *Hunk
	old, nw, kept := 0, 0, 0
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			files = append(files, DiffFile{Status: "modified", Hunks: []Hunk{}})
			f, h = &files[len(files)-1], nil
			f.OldPath, f.Path = gitPaths(strings.TrimPrefix(l, "diff --git "))
			if kept >= max {
				f.Cut = true
			}
		case f == nil:
		case h == nil && strings.HasPrefix(l, "new file mode"):
			f.Status = "added"
		case h == nil && strings.HasPrefix(l, "deleted file mode"):
			f.Status = "removed"
		case h == nil && strings.HasPrefix(l, "rename from "):
			f.Status, f.OldPath = "renamed", strings.TrimPrefix(l, "rename from ")
		case h == nil && strings.HasPrefix(l, "rename to "):
			f.Path = strings.TrimPrefix(l, "rename to ")
		case h == nil && (strings.HasPrefix(l, "Binary files ") || l == "GIT binary patch"):
			f.Binary = true
		case h == nil && strings.HasPrefix(l, "+++ ") && l != "+++ /dev/null":
			f.Path = strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/")
		case strings.HasPrefix(l, "@@ "):
			old, nw = hunkStart(l)
			f.Hunks = append(f.Hunks, Hunk{Header: hunkHeader(l), Lines: []Line{}})
			h = &f.Hunks[len(f.Hunks)-1]
		case h == nil:
		case strings.HasPrefix(l, "+"):
			f.Added++
			keep(f, h, &kept, max, Line{Kind: "add", New: nw, Text: l[1:]})
			nw++
		case strings.HasPrefix(l, "-"):
			f.Removed++
			keep(f, h, &kept, max, Line{Kind: "del", Old: old, Text: l[1:]})
			old++
		case strings.HasPrefix(l, " "):
			keep(f, h, &kept, max, Line{Kind: "same", Old: old, New: nw, Text: l[1:]})
			old, nw = old+1, nw+1
		}
	}
	// A hunk the limit left empty is not shown.
	for i := range files {
		hs := files[i].Hunks[:0]
		for _, h := range files[i].Hunks {
			if len(h.Lines) > 0 {
				hs = append(hs, h)
			}
		}
		files[i].Hunks = hs
	}
	return files
}

// keep adds line to h while fewer than max lines are kept, else marks f cut.
func keep(f *DiffFile, h *Hunk, kept *int, max int, line Line) {
	if *kept >= max {
		f.Cut = true
		return
	}
	h.Lines = append(h.Lines, line)
	*kept++
}

// gitPaths reads "a/OLD b/NEW" of a diff's first line; for paths with
// spaces it is a guess, which "+++ b/NEW" and "rename to" put right.
func gitPaths(s string) (old, nw string) {
	if i := strings.LastIndex(s, " b/"); i >= 0 {
		return strings.TrimPrefix(s[:i], "a/"), s[i+3:]
	}
	return "", s
}

// hunkStart reads where "@@ -OLD,n +NEW,m @@" starts in each file.
func hunkStart(l string) (old, nw int) {
	for _, part := range strings.Fields(l) {
		n, _, _ := strings.Cut(part[1:], ",")
		v, err := strconv.Atoi(n)
		switch {
		case err != nil:
		case strings.HasPrefix(part, "-"):
			old = v
		case strings.HasPrefix(part, "+"):
			nw = v
		}
	}
	return old, nw
}

// hunkHeader is what follows a hunk's "@@ ... @@": the function or section
// it is in, if Git found one.
func hunkHeader(l string) string {
	if i := strings.Index(l[2:], "@@"); i >= 0 {
		return strings.TrimSpace(l[2+i+2:])
	}
	return ""
}
