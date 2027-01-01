package gitserver

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Status is whether a change may be merged now, and if not, why.
type Status struct {
	Mergeable bool `json:"mergeable"`
	// Why lists what stands in the way, in words for people and agents.
	Why       []string `json:"why,omitempty"`
	Approvals int      `json:"approvals"` // that count, on its head
	Needed    int      `json:"needed"`
	Approvers []string `json:"approvers,omitempty"`
	Rejected  []string `json:"rejected,omitempty"` // who asks for changes
	Checks    []Check  `json:"checks,omitempty"`   // of its head
	Conflicts bool     `json:"conflicts,omitempty"`
	Behind    bool     `json:"behind,omitempty"` // its head is already in its base
}

// latestReviews keeps each reviewer's last approval or request for
// changes; comments do not change a stance.
func latestReviews(c *Change) map[string]Review {
	last := map[string]Review{}
	for _, rv := range c.Reviews {
		if rv.Dismissed || rv.State == Commented {
			continue
		}
		last[strings.ToLower(rv.Author)] = rv
	}
	return last
}

// status says whether c may be merged into its base: open, its head not
// in base already, no conflict, its rule's approvals and checks.
func (s *Server) status(ctx context.Context, r *Repo, c *Change, checks []Check) Status {
	st := Status{}
	if c.State != Open {
		st.Why = append(st.Why, "it is "+c.State)
		return st
	}
	b := s.bare(r)
	base, _ := b.Branch(ctx, c.Base)
	head, _ := b.Branch(ctx, c.Head)
	switch {
	case base == "":
		st.Why = append(st.Why, "its base branch "+c.Base+" is gone")
	case head == "":
		st.Why = append(st.Why, "its branch "+c.Head+" is gone")
	default:
		if in, _ := b.IsAncestor(ctx, head, base); in {
			st.Behind = true
			st.Why = append(st.Why, "its commits are in "+c.Base+" already")
		} else if out, err := b.run(ctx, nil, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", base, head); err != nil {
			st.Conflicts = true
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			files := ""
			if len(lines) > 1 {
				files = ": " + strings.Join(lines[1:], ", ")
			}
			st.Why = append(st.Why, "it conflicts with "+c.Base+files+"; merge "+c.Base+" into "+c.Head+" and solve them")
		}
	}
	st.Checks = checks
	rule := r.Rule(c.Base)
	for name, rv := range latestReviews(c) {
		_ = name
		switch {
		case rv.State == Rejected:
			st.Rejected = append(st.Rejected, rv.Author)
		case rv.State == Approved && rv.Counts && (rule == nil || !rule.DismissStale || rv.Commit == c.HeadSHA):
			st.Approvals++
			st.Approvers = append(st.Approvers, rv.Author)
		}
	}
	if rule != nil {
		st.Needed = rule.Approvals
		if st.Approvals < rule.Approvals {
			st.Why = append(st.Why, fmt.Sprintf("it needs %d approval(s) of %s, has %d", rule.Approvals, who(rule.Approvers), st.Approvals))
		}
		if rule.Rejections && len(st.Rejected) > 0 {
			st.Why = append(st.Why, strings.Join(st.Rejected, ", ")+" asked for changes")
		}
		for _, ctxName := range rule.Checks {
			state := ""
			for _, ck := range checks {
				if ck.Context == ctxName {
					state = ck.State
				}
			}
			switch state {
			case Success:
			case "":
				st.Why = append(st.Why, "the check "+ctxName+" has not run")
			default:
				st.Why = append(st.Why, "the check "+ctxName+" is "+state)
			}
		}
	}
	if rule != nil && rule.Build && c.HeadSHA != "" {
		if why := s.buildWhy(ctx, r, c, checks); why != "" {
			st.Why = append(st.Why, why)
		}
	}
	// Files that do not parse, or that Garrison would refuse, are never
	// merged, whatever the rule (FilesContext).
	for _, ck := range checks {
		if ck.Context == FilesContext && ck.State == Failure {
			st.Why = append(st.Why, "the check "+FilesContext+" failed: "+ck.Description)
		}
	}
	st.Mergeable = len(st.Why) == 0
	return st
}

func who(roles []string) string {
	if len(roles) == 0 {
		return "anyone who may write"
	}
	return strings.Join(roles, " or ")
}

// mayMerge tells whether the caller may merge into base under r's rules.
func mayMerge(c *Caller, u *Unit, r *Repo, base string) bool {
	if c.Platform {
		return true
	}
	if LevelOf(c.Account, u, r) < Write {
		return false
	}
	rule := r.Rule(base)
	if rule == nil || len(rule.Mergers) == 0 {
		return true
	}
	return inRoles(c.Account, u, rule.Mergers)
}

// mayApprove tells whether a's approval counts for base.
func mayApprove(a *Account, u *Unit, r *Repo, base string) bool {
	if LevelOf(a, u, r) < Write {
		return false
	}
	rule := r.Rule(base)
	if rule == nil || len(rule.Approvers) == 0 {
		return true
	}
	return inRoles(a, u, rule.Approvers)
}

// afterPush compares the branches with before: events for the feed, open
// changes whose head moved, changes whose commits reached their base by
// a push (merged then), and mirrors.
func (s *Server) afterPush(ctx context.Context, c *Caller, r *Repo, before map[string]string) {
	b := s.bare(r)
	after, err := b.Branches(ctx)
	if err != nil {
		log.Printf("git: %s: after a push: %v", r.Full(), err)
		return
	}
	moved := map[string]string{}
	for name, sha := range after {
		old := before[name]
		if old == sha {
			continue
		}
		moved[name] = sha
		e := Event{Kind: EvPush, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Branch: name, Before: old, After: sha, URL: s.URL + "/" + r.Full()}
		if old == "" {
			s.Events.Publish(Event{Kind: EvBranchCreated, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Branch: name, After: sha})
		}
		// The commits new here: since the branch's last commit, or for a new
		// branch, those no branch had before.
		args := []string{"log", "--reverse", "--format=%s", "--max-count=50", sha, "--not"}
		if old != "" {
			args = append(args, old)
		} else {
			for _, other := range before {
				args = append(args, other)
			}
		}
		if out, err := b.run(ctx, nil, nil, append(args, "--")...); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if l != "" {
					e.Commits = append(e.Commits, l)
				}
			}
		}
		s.Events.Publish(e)
		s.checkFiles(ctx, c, r, name, old, sha)
	}
	var deleted []string
	for name, old := range before {
		if _, ok := after[name]; !ok {
			deleted = append(deleted, name)
			s.Events.Publish(Event{Kind: EvBranchDeleted, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Branch: name, Before: old})
		}
	}
	if len(moved) > 0 || len(deleted) > 0 {
		s.notePushers(c, r, before, moved, deleted)
	}
	if len(moved) == 0 {
		return
	}
	var events []Event
	err = s.Store.Update(func(tx *Tx) error {
		changes, err := tx.Changes(r.ID)
		if err != nil {
			return err
		}
		for i := range changes {
			ch := &changes[i]
			if ch.State != Open {
				continue
			}
			dirty := false
			if sha, ok := moved[ch.Head]; ok && sha != ch.HeadSHA {
				ch.HeadSHA = sha
				dirty = true
				ch.Outside = ch.Outside || c.outside()
				if ch.Auto != nil && (c.limited() || !strings.EqualFold(ch.Auto.By, c.Name())) {
					ch.Auto = nil // they did not ask for this commit
				}
				events = append(events, Event{Kind: EvChangeUpdated, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Head: ch.Head, Base: ch.Base, After: sha})
			}
			if base, ok := moved[ch.Base]; ok {
				ch.BaseSHA = base
				dirty = true
				if in, _ := b.IsAncestor(ctx, ch.HeadSHA, base); in && ch.HeadSHA != "" {
					now := time.Now().UTC()
					ch.State, ch.Merged, ch.Closed = Merged, &Merge{By: c.Name(), Commit: ch.HeadSHA, At: now}, &now
					events = append(events, Event{Kind: EvChangeMerged, Unit: r.Unit, Repo: r.Name, Actor: c.Name(), Change: ch.Number, Title: ch.Title, Body: ch.Body, Head: ch.Head, Base: ch.Base, After: ch.HeadSHA})
				}
			}
			if dirty {
				if err := tx.PutChange(r, ch); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("git: %s: changes after a push: %v", r.Full(), err)
	}
	for _, e := range events {
		s.Events.Publish(e)
	}
	s.wakeAuto(r.ID)
	s.mirror(ctx, r)
}

// notePushers records who pushed to which branch: a new branch starts
// with its maker, a deleted one is forgotten.
func (s *Server) notePushers(c *Caller, r *Repo, before, moved map[string]string, deleted []string) {
	err := s.Store.Update(func(tx *Tx) error {
		cur, err := tx.RepoByID(r.ID)
		if err != nil {
			return err
		}
		if cur.Pushers == nil {
			cur.Pushers = map[string][]string{}
		}
		who := c.Name()
		for name := range moved {
			if before[name] == "" {
				cur.Pushers[name] = []string{who}
			} else if !slices.Contains(cur.Pushers[name], who) {
				cur.Pushers[name] = append(cur.Pushers[name], who)
			}
		}
		for name := range moved {
			if before[name] == "" {
				delete(cur.Outside, name)
			}
			if c.outside() {
				if cur.Outside == nil {
					cur.Outside = map[string]bool{}
				}
				cur.Outside[name] = true
			}
		}
		for _, name := range deleted {
			delete(cur.Pushers, name)
			delete(cur.Outside, name)
		}
		r.Pushers, r.Outside = cur.Pushers, cur.Outside
		return tx.PutRepo(cur)
	})
	if err != nil {
		log.Printf("git: %s: who pushed: %v", r.Full(), err)
	}
}

// mirror pushes the repo to its mirrors, each as it is now.
func (s *Server) mirror(ctx context.Context, r *Repo) {
	for _, m := range r.Mirrors {
		u, err := url.Parse(m.URL)
		if err != nil || u.Scheme != "https" {
			continue
		}
		if m.Password != "" {
			u.User = url.UserPassword(m.Username, m.Password)
			if m.Username == "" {
				u.User = url.UserPassword("oauth2", m.Password)
			}
		}
		go func(target string, shown string) {
			cmd := exec.CommandContext(context.WithoutCancel(ctx), "git", "push", "--mirror", "--quiet", target)
			cmd.Dir = s.bare(r).Dir
			cmd.Env = gitEnv("GIT_DIR=" + s.bare(r).Dir)
			msg := ""
			if out, err := cmd.CombinedOutput(); err != nil {
				msg = fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(out)))
				if m.Password != "" {
					msg = strings.ReplaceAll(msg, m.Password, "***")
				}
				log.Printf("git: %s: mirror to %s: %s", r.Full(), shown, msg)
			}
			s.mirrorDone(r.ID, shown, msg)
		}(u.String(), m.URL)
	}
}

// mirrorDone keeps the outcome of a push to the mirror at target.
func (s *Server) mirrorDone(id int64, target, msg string) {
	err := s.Store.Update(func(tx *Tx) error {
		cur, err := tx.RepoByID(id)
		if err != nil {
			return err
		}
		for i := range cur.Mirrors {
			if cur.Mirrors[i].URL == target && cur.Mirrors[i].LastError != msg {
				cur.Mirrors[i].LastError = msg
				return tx.PutRepo(cur)
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("git: mirror to %s: %v", target, err)
	}
}
