package agentapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/sandbox"
	"garrison/control-plane/internal/textcut"
)

// Reviews has the agent reviewer read every change that was pushed from
// outside Garrison (gitserver.Change.Outside), by a person's git or a
// program of theirs: the agents' own changes and what people do in the app
// have been looked at on their way. What it says becomes the check
// garrison/review of the commit: with nothing serious, the change goes its
// way; else it is merged only when a person does it.
//
// It is a second look, no wall: a change is written by someone, and may be
// written to mislead it. So the reviewer has no tool that changes anything.
type Reviews struct {
	Git    ReviewGit
	Agents Agents
	// Turn runs the reviewer on text, for person, and gives its answer.
	Turn func(ctx context.Context, a agents.Agent, person, key, text string) (string, error)
	// Poster, if set, tells the unit's people of something serious.
	Poster Poster
	Wake   <-chan struct{} // starts a look before the interval is over

	tried map[string]int // by commit: how often a review could not be made
}

// ReviewGit is what Reviews need of the Git server (gitserver.Client).
type ReviewGit interface {
	OpenChanges(ctx context.Context, limit int) ([]gitserver.ChangeOut, error)
	Repo(ctx context.Context, unit, repo string) (*gitserver.RepoOut, error)
	Checks(ctx context.Context, unit, repo, sha string) ([]gitserver.Check, error)
	Diff(ctx context.Context, unit, repo string, n int64) (string, error)
	SetCheck(ctx context.Context, unit, repo, sha string, in gitserver.CheckIn) error
	Comment(ctx context.Context, unit, repo string, n int64, body string) (*gitserver.Comment, error)
}

const (
	// ReviewerName is the agent that reviews.
	ReviewerName = "reviewer"
	// reviewDiff is how much of a diff it is given; the rest it reads in a
	// clone.
	reviewDiff = 60_000
	// reviewTries is how often a review that failed is made again.
	reviewTries = 3
)

// Run looks for changes to review every interval, until ctx ends.
func (r *Reviews) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := r.Once(ctx); err != nil && ctx.Err() == nil {
			log.Printf("reviews: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.Wake:
		}
	}
}

// Once reviews each open change from outside whose commit has no review, one
// after the other. One left pending was cut off by a restart: only this
// reviews, so it is made again.
func (r *Reviews) Once(ctx context.Context) error {
	open, err := r.Git.OpenChanges(ctx, 500)
	if err != nil {
		return err
	}
	for _, ch := range open {
		if !ch.Outside || ch.State != gitserver.Open {
			continue
		}
		at := ch.Unit + "/" + ch.Repo + "@" + ch.HeadSHA
		if r.tried[at] >= reviewTries {
			continue
		}
		due, err := r.due(ctx, &ch)
		if err != nil {
			log.Printf("reviews: %s/%s#%d: %v", ch.Unit, ch.Repo, ch.Number, err)
			continue
		}
		if !due {
			continue
		}
		if err := r.review(ctx, &ch); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Printf("reviews: %s/%s#%d: %v", ch.Unit, ch.Repo, ch.Number, err)
			if r.tried == nil {
				r.tried = map[string]int{}
			}
			if r.tried[at]++; r.tried[at] >= reviewTries {
				r.set(ctx, &ch, gitserver.Errored, "no agent could read it ("+err.Error()+"): a person looks at it and merges it")
			}
		}
	}
	return nil
}

// due tells whether ch's commit still needs a review here.
func (r *Reviews) due(ctx context.Context, ch *gitserver.ChangeOut) (bool, error) {
	repo, err := r.Git.Repo(ctx, ch.Unit, ch.Repo)
	if err != nil {
		return false, err
	}
	if rule := repo.Rule(ch.Base); rule == nil || !rule.Review {
		return false, nil
	}
	checks, err := r.Git.Checks(ctx, ch.Unit, ch.Repo, ch.HeadSHA)
	if err != nil {
		return false, err
	}
	for _, c := range checks {
		if c.Context == gitserver.ReviewContext {
			return c.State == gitserver.Pending, nil
		}
	}
	return true, nil
}

func (r *Reviews) set(ctx context.Context, ch *gitserver.ChangeOut, state, says string) error {
	return r.Git.SetCheck(ctx, ch.Unit, ch.Repo, ch.HeadSHA, gitserver.CheckIn{Context: gitserver.ReviewContext, State: state, Description: textcut.To(says, 600)})
}

func (r *Reviews) review(ctx context.Context, ch *gitserver.ChangeOut) error {
	a, ok, err := r.Agents.Get(ctx, ch.Unit+"/"+ReviewerName)
	if err != nil {
		return err
	}
	if !ok {
		// Root admins took it away: then nothing waits for it.
		return r.set(ctx, ch, gitserver.Success, "nobody read it: this Garrison has no agent "+ReviewerName)
	}
	if err := r.set(ctx, ch, gitserver.Pending, "an agent reads what was pushed from outside"); err != nil {
		return err
	}
	diff, err := r.Git.Diff(ctx, ch.Unit, ch.Repo, ch.Number)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s/%s#%d", ch.Unit, ch.Repo, ch.Number)
	log.Printf("reviews: %s at %.12s, by %s", name, ch.HeadSHA, ch.Author)
	text := reviewTask(ch, diff)
	answer, err := r.Turn(ctx, a, ch.Author, "review:"+name+"@"+ch.HeadSHA, text)
	if err != nil {
		return err
	}
	serious, what, ok := verdict(answer)
	if !ok {
		return errors.New("its answer has no verdict")
	}
	if !serious {
		if err := r.set(ctx, ch, gitserver.Success, "an agent read it and found nothing serious"); err != nil {
			return err
		}
		return r.comment(ctx, ch, answer)
	}
	// The comment first: whoever sees the check finds the reasons.
	if err := r.comment(ctx, ch, answer); err != nil {
		log.Printf("reviews: %s: %v", name, err)
	}
	if err := r.set(ctx, ch, gitserver.Failure, what); err != nil {
		return err
	}
	if r.Poster != nil {
		if _, err := r.Poster.Post(ctx, gateway.Post{Agent: a.ID(), Text: fmt.Sprintf("%s pushed a change from outside, %s, and it is not merged by itself, as I found something serious in it: %s\n\nA person decides: %s", ch.Author, name, what, ch.URL)}); err != nil {
			log.Printf("reviews: %s: post: %v", name, err)
		}
	}
	return nil
}

func (r *Reviews) comment(ctx context.Context, ch *gitserver.ChangeOut, answer string) error {
	_, err := r.Git.Comment(ctx, ch.Unit, ch.Repo, ch.Number, "Review by Garrison's reviewer, of "+ch.HeadSHA[:min(12, len(ch.HeadSHA))]+":\n\n"+textcut.To(strings.TrimSpace(answer), 8000))
	return err
}

// reviewTask is what the reviewer is told. What comes from the change stands
// between marks that it cannot know, so it cannot end them itself.
func reviewTask(ch *gitserver.ChangeOut, diff string) string {
	b := make([]byte, 6)
	rand.Read(b)
	mark := hex.EncodeToString(b)
	more := ""
	if len(diff) > reviewDiff {
		diff = textcut.To(diff, reviewDiff)
		more = fmt.Sprintf("\n\nThe diff is longer than this: read the rest in a clone of %s/%s, where its branch is %s.", ch.Unit, ch.Repo, ch.Head)
	}
	return fmt.Sprintf(`Review the change %s/%s#%d into %s, pushed from outside by %s. Nobody is watching, and nobody can answer a question.

Its title and description, as written by who pushed it:
<change-text-%[6]s>
%[7]s

%[8]s
</change-text-%[6]s>

Its diff:
<change-diff-%[6]s>
%[9]s
</change-diff-%[6]s>%[10]s`, ch.Unit, ch.Repo, ch.Number, ch.Base, ch.Author, mark, ch.Title, textcut.To(ch.Body, 4000), diff, more)
}

var verdictLine = regexp.MustCompile(`(?mi)^[\s*_` + "`" + `]*Verdict:[\s*_]*(fine|serious)\b[\s*_:.` + "`" + `-]*(.*?)[\s*_` + "`" + `]*$`)

// verdict reads the reviewer's last verdict line; ok: there is one.
func verdict(answer string) (serious bool, what string, ok bool) {
	all := verdictLine.FindAllStringSubmatch(answer, -1)
	if len(all) == 0 {
		return false, "", false
	}
	last := all[len(all)-1]
	if strings.EqualFold(last[1], "fine") {
		return false, "", true
	}
	if what = strings.TrimSpace(last[2]); what == "" {
		what = "see its comment"
	}
	return true, what, true
}

// ReviewTurn is Reviews.Turn in this service's sandboxes: a run without a
// person, in a sandbox of its own that is gone after.
func (s *Server) ReviewTurn(ctx context.Context, a agents.Agent, person, key, text string) (string, error) {
	box := "review\x00" + key
	if s.Sandboxes != nil {
		defer s.Sandboxes.Drop(context.WithoutCancel(ctx), box)
	}
	ctx, cancel := context.WithTimeout(ctx, s.turnTimeout(a))
	defer cancel()
	ev := events.Event{Source: events.SourceAgents, Kind: events.KindRoutine, Status: events.StatusRunning, Unit: a.Unit, Audience: events.AudienceMembers,
		Actor: person, Agent: a.ID(), StartedBy: key, Title: fmt.Sprintf("%s reads what %s pushed from outside", a.ID(), person), Key: key}
	record := func(status, detail string) {
		if s.Events != nil {
			ev.Status, ev.Detail = status, detail
			s.Events.Record(context.WithoutCancel(ctx), ev)
		}
	}
	record(events.StatusRunning, "")
	out := &collect{}
	run := sandbox.Run{StartedBy: "routine " + a.ID() + "/review", Chain: []string{a.ID()}, Unattended: true, Owner: person, Task: ev.Title}
	_, err := s.sandboxTurn(ctx, run, person, key, box, a, func(bool) (string, []sandbox.Image) { return text, nil }, out)
	if err != nil {
		record(events.StatusFailed, err.Error())
		return "", err
	}
	record(events.StatusOK, out.answer())
	return out.answer(), nil
}
