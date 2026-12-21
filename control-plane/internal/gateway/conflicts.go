package gateway

// Pull requests that conflict with their base. Two proposals on the same
// file conflict as soon as one of them is merged (the operator setting up
// an app opens a stack, a routine and grants side by side), so the order
// of merging decided which one broke. The gateway repairs what it can
// without a person:
//
//   - a change whose every file is already as it wants it on the base
//     (another pull request did the same) is closed, saying by what;
//   - a change whose conflicts are all in the lists of a unit's config
//     (routines.yaml, grants.yaml, members.yaml, ...) is applied again,
//     entry by entry, onto the base as it is now: what it adds and
//     removes, the rest as the base has it. A branch is not moved under its author, so
//     the result is a new pull request by the same author, with the same
//     title, and the old one is closed with a link to it;
//   - anything else (code, prose) is left to a person or an agent: the
//     feed records a conflict, which a routine on_event {kind: conflict}
//     can take up.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/events"
)

// conflictPR is what repairing a pull request needs to know of it.
type conflictPR struct {
	Number    int
	Title     string
	Body      string
	Author    string
	Head      string // its branch
	HeadSHA   string
	Base      string // the branch it goes into
	BaseSHA   string
	MergeBase string
}

// errUnresolved: a conflict the gateway leaves to a person or an agent.
var errUnresolved = errors.New("not resolved by itself")

// repairConflict closes pr of ns/repo when its change is already on its
// base, or replaces it by one made again on the base as it is now; it says
// what it did, for the pull request and the feed. errUnresolved: neither.
func (m *Members) repairConflict(ctx context.Context, ns, repo string, pr conflictPR) (string, error) {
	g := m.Git
	files, err := g.pullFiles(ctx, ns, repo, pr.Number)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errUnresolved
	}
	read := func(ref, path string) (string, bool, error) { return m.readAt(ctx, ns, repo, ref, path) }
	merged := map[string]string{}
	already := true
	var unresolved []string
	for _, f := range files {
		head, inHead, err := read(pr.HeadSHA, f)
		if err != nil {
			return "", err
		}
		base, inBase, err := read(pr.BaseSHA, f)
		if err != nil {
			return "", err
		}
		if !inHead {
			if inBase {
				already = false
				unresolved = append(unresolved, f) // a removal on a base that kept the file
			}
			continue
		}
		if inBase && base == head {
			continue // the base has it as this change wants it
		}
		already = false
		from, inFrom, err := read(pr.MergeBase, f)
		if err != nil {
			return "", err
		}
		switch {
		case !inBase && inFrom:
			// The base removed what the change edits: whether it should
			// come back is for a person or an agent to decide.
			unresolved = append(unresolved, f)
		case !inBase || (inFrom && base == from):
			merged[f] = head // the base never changed it: the change's own
		case repo == ConfigRepo && strings.HasSuffix(f, ".yaml"):
			out, ok := mergeLists(from, head, base)
			if !ok {
				unresolved = append(unresolved, f)
				continue
			}
			merged[f] = out
		default:
			unresolved = append(unresolved, f)
		}
	}
	link := func(n int) string { return fmt.Sprintf("%s/%s#%d", ns, repo, n) }
	if already {
		if err := m.closePR(ctx, ns, repo, pr.Number, fmt.Sprintf(
			"Closed by Garrison: everything this change wants is already on %s, through other changes merged meanwhile. Nothing is lost.", pr.Base)); err != nil {
			return "", err
		}
		return fmt.Sprintf("closed %s: its change is already on %s", link(pr.Number), pr.Base), nil
	}
	if len(unresolved) > 0 {
		return strings.Join(unresolved, ", "), errUnresolved
	}
	// Made again on the base as it is now, as its author.
	branch := pr.Head + "-up"
	note := fmt.Sprintf("Made again by Garrison on %s as it is now, from %s, which conflicted with it: the same change, entry by entry (%s). Approvals of %s do not carry over.",
		pr.Base, link(pr.Number), strings.Join(slices.Sorted(mapKeys(merged)), ", "), link(pr.Number))
	// Into the same branch, as it was when merged was made.
	c, err := g.ProposeOn(ctx, pr.Author, ns, repo, pr.Base, pr.BaseSHA, merged, pr.Title, pr.Body, branch, note)
	if err != nil {
		return "", fmt.Errorf("making %s again: %w", link(pr.Number), err)
	}
	if err := m.closePR(ctx, ns, repo, pr.Number, fmt.Sprintf(
		"Replaced by Garrison with %s: %s has moved on and this change conflicted with it, so it was made again on top of it, entry by entry.", link(c.Number), pr.Base)); err != nil {
		return "", err
	}
	return fmt.Sprintf("replaced %s by %s, made again on %s", link(pr.Number), link(c.Number), pr.Base), nil
}

// closeIfDone closes pr when every file it changes is already on its base
// as it wants it, and says so; "" when something is left to do.
func (m *Members) closeIfDone(ctx context.Context, ns, repo string, pr conflictPR) (string, error) {
	files, err := m.Git.pullFiles(ctx, ns, repo, pr.Number)
	if err != nil || len(files) == 0 {
		return "", err
	}
	// By each file's entry, its mode with its content: a change that only
	// makes a script executable is not on the base until that is.
	head, err := m.entries(ctx, ns, repo, pr.HeadSHA)
	if err != nil {
		return "", err
	}
	base, err := m.entries(ctx, ns, repo, pr.BaseSHA)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if head[f] != base[f] {
			return "", nil
		}
	}
	if err := m.closePR(ctx, ns, repo, pr.Number, fmt.Sprintf(
		"Closed by Garrison: everything this change wants is already on %s, through other changes merged meanwhile. Nothing is lost.", pr.Base)); err != nil {
		return "", err
	}
	return fmt.Sprintf("closed %s/%s#%d: its change is already on %s", ns, repo, pr.Number, pr.Base), nil
}

// entries are the files of ns/repo at ref, each as its type, mode and
// object.
func (m *Members) entries(ctx context.Context, ns, repo, ref string) (map[string]string, error) {
	list, err := m.Git.as("").Tree(ctx, ns, repo, ref)
	if err != nil {
		return nil, gerr(err)
	}
	out := make(map[string]string, len(list))
	for _, e := range list {
		out[e.Path] = e.Type + " " + e.Mode + " " + e.SHA
	}
	return out, nil
}

// readAt reads a file of ns/repo at ref; ok is false when it is not there.
func (m *Members) readAt(ctx context.Context, ns, repo, ref, path string) (string, bool, error) {
	return m.Git.raw(ctx, "", ns, repo, path, ref)
}

// closePR comments on a change and closes it, as the platform.
func (m *Members) closePR(ctx context.Context, ns, repo string, number int, comment string) error {
	g := m.Git
	if _, err := g.Git.Comment(ctx, ns, repo, int64(number), comment); err != nil {
		return err
	}
	return g.Git.CloseChange(ctx, ns, repo, int64(number))
}

// recordConflict tells the feed about a conflict and what became of it.
func (m *Members) recordConflict(ctx context.Context, ns, repo string, number int, status, title, detail string) {
	if m.Events == nil {
		return
	}
	m.Events.Record(ctx, events.Event{Source: events.SourceGateway, Kind: events.KindConflict, Status: status, Unit: ns, Repo: repo,
		PR: number, Title: title, Detail: detail, Key: fmt.Sprintf("conflict:%s/%s#%d:%s", ns, repo, number, status)})
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// mergeLists merges two changes to a YAML file of lists: from is the
// common start, head and base each changed it. The file is a list, or a
// map of lists and values (members.yaml: admins, members). Entries are
// compared whole: what head adds and removes is applied to base; a value
// both changed differently is no merge. ok is false then, or for any
// other shape.
func mergeLists(from, head, base string) (string, bool) {
	var f, h, b any
	if yaml.Unmarshal([]byte(from), &f) != nil || yaml.Unmarshal([]byte(head), &h) != nil || yaml.Unmarshal([]byte(base), &b) != nil {
		return "", false
	}
	out, ok := mergeValue(f, h, b)
	if !ok {
		return "", false
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func mergeValue(from, head, base any) (any, bool) {
	switch h := head.(type) {
	case []any:
		fl, _ := from.([]any)
		bl, ok := base.([]any)
		if !ok && base != nil {
			return nil, false
		}
		return mergeEntries(fl, h, bl), true
	case map[string]any:
		fm, _ := from.(map[string]any)
		bm, ok := base.(map[string]any)
		if !ok && base != nil {
			return nil, false
		}
		out := map[string]any{}
		for k, v := range bm {
			out[k] = v
		}
		keys := map[string]bool{}
		for k := range h {
			keys[k] = true
		}
		for k := range fm {
			keys[k] = true
		}
		for k := range keys {
			hv, inH := h[k]
			fv, inF := fm[k]
			bv := bm[k]
			if inH && inF && sameValue(hv, fv) {
				continue // head left it: base's stays
			}
			switch {
			case !inH:
				if sameValue(bv, fv) {
					delete(out, k) // head removed it, base did not change it
				} else if bv != nil {
					return nil, false
				}
			default:
				if _, isList := hv.([]any); isList {
					v, ok := mergeValue(fv, hv, bv)
					if !ok {
						return nil, false
					}
					out[k] = v
				} else if bv == nil || sameValue(bv, fv) || sameValue(bv, hv) {
					out[k] = hv
				} else {
					return nil, false // both changed this value, each its own way
				}
			}
		}
		return out, true
	}
	return nil, false
}

// mergeEntries is base with what head added to from and without what it
// removed; added entries go at the end, in head's order.
func mergeEntries(from, head, base []any) []any {
	key := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	inFrom, inHead := map[string]int{}, map[string]int{}
	for _, v := range from {
		inFrom[key(v)]++
	}
	for _, v := range head {
		inHead[key(v)]++
	}
	out := []any{}
	present := map[string]bool{}
	for _, v := range base {
		k := key(v)
		if inFrom[k] > 0 && inHead[k] == 0 {
			continue // head removed it
		}
		out = append(out, v)
		present[k] = true
	}
	for _, v := range head {
		k := key(v)
		if inFrom[k] == 0 && !present[k] {
			out = append(out, v)
			present[k] = true
		}
	}
	return out
}

// sameValue tells whether two YAML values are equal.
func sameValue(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// logRepair logs what became of a conflict.
func logRepair(key, what string) { log.Printf("changes: %s: %s", key, what) }
