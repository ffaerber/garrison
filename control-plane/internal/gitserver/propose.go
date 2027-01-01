package gitserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// Proposing by a push, and merging when green (docs/git.md, "main").
//
// Nobody pushes to a protected main. git push origin HEAD:refs/for/main
// takes its place: the server puts the commits on a branch of their own,
// opens a change into main, and merges it, in the name of who pushed, as
// soon as its rule allows it: its build passed, and where the unit asks for
// one, somebody approved.

const (
	// ForPrefix is where a push proposes: refs/for/<branch>.
	ForPrefix = "refs/for/"
	// ProposedBranch starts the branches such a push makes, as the agents'
	// proposals do (gateway.ChangeBranch).
	ProposedBranch = "change/"
	// NotEnded is in why a change cannot be merged when only a build that
	// has not ended holds it back.
	NotEnded = "its build has not ended"
)

// proposes is the branch a ref proposes to.
func proposes(ref string) (base string, ok bool) { return strings.CutPrefix(ref, ForPrefix) }

// buildWhy says what its build has against merging c, "" if nothing: it
// passed, or the repo's .garrison/build.yaml, as c has it, does not build it.
func (s *Server) buildWhy(ctx context.Context, r *Repo, c *Change, checks []Check) string {
	for _, ck := range checks {
		if ck.Context != BuildContext {
			continue
		}
		switch ck.State {
		case Success:
			return ""
		case Pending:
			return NotEnded
		}
		return "its build failed: read its log, and push what repairs it to " + c.Head
	}
	if s.Builds == nil {
		return ""
	}
	b := s.bare(r)
	data, err := b.Read(ctx, c.HeadSHA, BuildFile)
	if errors.Is(err, ErrNotFound) {
		return ""
	}
	var files []string
	if err == nil {
		var changed []ChangedFile
		if changed, err = b.Files(ctx, c.Base, c.HeadSHA); err == nil {
			for _, f := range changed {
				files = append(files, f.Path)
			}
		}
	}
	if err != nil {
		log.Printf("git: %s#%d: whether it builds: %v", r.Full(), c.Number, err)
		return "whether it builds cannot be told right now"
	}
	wants, err := s.Builds(data, c.Head, files)
	if err != nil {
		return "its build cannot start: " + err.Error()
	}
	if wants {
		return NotEnded
	}
	return ""
}

// propose makes the change of a push to refs/for/<base>, whose commits are
// in the repo at that ref: on the branch of the pusher's own open proposal,
// if the commits go on from it, else on a new one. It says what to tell
// the pusher.
func (s *Server) propose(ctx context.Context, c *Caller, r *Repo, u *Unit, ref, base string) (string, error) {
	defer s.lock(r.ID)()
	b := s.bare(r)
	sha, err := b.Resolve(ctx, ref)
	if err != nil {
		return "", err
	}
	if err := b.SetRef(ctx, ref, "", sha); err != nil {
		return "", err
	}
	before, err := b.Branches(ctx)
	if err != nil {
		return "", err
	}
	tip := before[base]
	if tip == "" {
		return "", fmt.Errorf("%w: there is no branch %s", ErrNotFound, base)
	}
	if in, _ := b.IsAncestor(ctx, sha, tip); in {
		return "nothing to propose: " + base + " has these commits already", nil
	}
	var all []Change
	if err := s.Store.View(func(tx *Tx) (err error) { all, err = tx.Changes(r.ID); return }); err != nil {
		return "", err
	}
	for i := range all {
		ch := &all[i]
		if ch.State != Open || ch.Base != base || ch.Via != c.via() || ch.Auto == nil && !c.limited() || !strings.EqualFold(ch.Author, c.Name()) || !strings.HasPrefix(ch.Head, ProposedBranch) || before[ch.Head] == "" {
			continue
		}
		if on, _ := b.IsAncestor(ctx, before[ch.Head], sha); !on {
			continue
		}
		if sha != before[ch.Head] {
			if err := b.SetRef(ctx, "refs/heads/"+ch.Head, sha, before[ch.Head]); err != nil {
				return "", err
			}
			s.afterPush(ctx, c, r, before)
		}
		return s.proposed(r, ch), nil
	}
	head := fmt.Sprintf("%s%s-%d", ProposedBranch, strings.ToLower(c.Name()), time.Now().UnixMilli())
	if err := b.SetRef(ctx, "refs/heads/"+head, sha, ""); err != nil {
		return "", err
	}
	s.afterPush(ctx, c, r, before)
	in := ChangeIn{Head: head, Base: base, Auto: mayAuto(c, u, r, base) == nil}
	msg, err := b.line(ctx, "log", "-1", "--format=%B", sha)
	if err != nil {
		return "", err
	}
	in.Title, in.Body, _ = strings.Cut(strings.TrimSpace(msg), "\n")
	in.Body = strings.TrimSpace(in.Body)
	if strings.TrimSpace(in.Title) == "" {
		in.Title = "Changes by " + c.Name()
	}
	ch, err := s.newChange(ctx, c, r, in)
	if err != nil {
		return "", err
	}
	return s.proposed(r, ch), nil
}

// proposed tells a pusher of their change.
func (s *Server) proposed(r *Repo, ch *Change) string {
	what := "it is merged into " + ch.Base + " by itself as soon as its build passed"
	if rule := r.Rule(ch.Base); rule != nil {
		if rule.Review {
			what = strings.Replace(what, "its build passed", "its build passed, an agent read it", 1)
		}
		if rule.Approvals > 0 {
			what += " and it is approved"
		}
	}
	if ch.Auto == nil {
		what = "someone who may merge into " + ch.Base + " does it there"
	}
	return fmt.Sprintf("change #%d: %s\n%s/%s/changes/%d", ch.Number, what, s.URL, r.Full(), ch.Number)
}

// mayAuto says why the caller may not have a change into base merged when
// green: it is for people, who could merge it themselves then.
func mayAuto(c *Caller, u *Unit, r *Repo, base string) error {
	switch {
	case c.limited():
		return fmt.Errorf("%w: what a program proposes, a person merges", ErrForbidden)
	case c.Account == nil || c.Account.Kind != KindPerson && !c.Platform:
		return fmt.Errorf("%w: only a person has a change merged when it is green", ErrForbidden)
	case !mayMerge(c, u, r, base):
		return fmt.Errorf("%w: you may not merge into %s of %s", ErrForbidden, base, r.Full())
	}
	return nil
}

// wakeAuto merges the repo's changes that wait for it and may be merged
// now, beside the request that may have changed that.
func (s *Server) wakeAuto(repo int64) {
	s.autos.Add(1)
	go func() {
		defer s.autos.Done()
		s.mergeWaiting(context.Background(), repo)
	}()
}

// mergeWaiting looks at each waiting change of the repo.
func (s *Server) mergeWaiting(ctx context.Context, id int64) {
	defer s.lock(id)()
	var repo *Repo
	var unit *Unit
	var all []Change
	err := s.Store.View(func(tx *Tx) (err error) {
		if repo, err = tx.RepoByID(id); err != nil {
			return err
		}
		if unit, err = tx.Unit(repo.Unit); err != nil {
			return err
		}
		all, err = tx.Changes(id)
		return err
	})
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			log.Printf("git: changes that wait to be merged: %v", err)
		}
		return
	}
	for i := range all {
		ch := &all[i]
		if ch.State != Open || ch.Auto == nil {
			continue
		}
		c := &Caller{Platform: strings.EqualFold(ch.Auto.By, s.platformAccount().Name)}
		err := s.Store.View(func(tx *Tx) (err error) { c.Account, err = tx.Account(ch.Auto.By); return })
		if c.Platform {
			c.Account, err = s.platformAccount(), nil
		}
		if err != nil || c.Account.Locked || mayAuto(c, unit, repo, ch.Base) != nil {
			continue // whoever asked may not merge it now
		}
		if rule := repo.Rule(ch.Base); rule != nil && rule.Review && ch.Outside && ch.Auto.Anyway != ch.HeadSHA && s.reviewState(repo, ch.HeadSHA) != Success {
			continue // until an agent read it, or a person merges it
		}
		var ae *apiError
		switch err := s.mergeNow(ctx, c, repo, ch, MergeIn{Head: ch.HeadSHA}); {
		case err == nil:
			log.Printf("git: %s#%d merged when green, for %s", repo.Full(), ch.Number, ch.Auto.By)
		case errors.As(err, &ae) || errors.Is(err, ErrConflict):
			// Not yet: looked at again when something changes.
		default:
			log.Printf("git: %s#%d, to be merged when green: %v", repo.Full(), ch.Number, err)
		}
	}
}

// reviewState is the state of ReviewContext on the commit; "" for none.
func (s *Server) reviewState(r *Repo, sha string) string {
	var checks []Check
	if err := s.Store.View(func(tx *Tx) (err error) { checks, err = tx.Checks(r.ID, sha); return }); err != nil {
		return ""
	}
	for _, c := range checks {
		if c.Context == ReviewContext {
			return c.State
		}
	}
	return ""
}

// wakeAllAutos looks at every repo once, at the start: what a change waited
// for may have come as the server stopped.
func (s *Server) wakeAllAutos() {
	var ids []int64
	err := s.Store.View(func(tx *Tx) error {
		units, err := tx.Units()
		if err != nil {
			return err
		}
		for _, u := range units {
			repos, err := tx.Repos(u.Name)
			if err != nil {
				return err
			}
			for _, r := range repos {
				ids = append(ids, r.ID)
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("git: changes that wait to be merged: %v", err)
	}
	for _, id := range ids {
		s.wakeAuto(id)
	}
}

// held keeps git's answer to a push back, until what is to be told with it
// is known.
type held struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (h *held) Header() http.Header         { return h.header }
func (h *held) WriteHeader(status int)      { h.status = status }
func (h *held) Write(p []byte) (int, error) { return h.body.Write(p) }

// send gives git's answer with says shown to the pusher, in the lines git
// prints as "remote:".
func (h *held) send(w http.ResponseWriter, caps, says []string) {
	out := h.body.Bytes()
	if rest, ok := bytes.CutSuffix(out, []byte("0000")); ok && len(says) > 0 && hasCap(caps, "side-band-64k") {
		out = bytes.Clone(rest)
		for _, l := range strings.Split(strings.Join(says, "\n"), "\n") {
			out = append(out, pkt("\x02Garrison: "+l+"\n")...)
		}
		out = append(out, "0000"...)
	}
	for k, vs := range h.header {
		if k != "Content-Length" {
			w.Header()[k] = vs
		}
	}
	if h.status != 0 {
		w.WriteHeader(h.status)
	}
	w.Write(out)
}
