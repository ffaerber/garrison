package home

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/events"
)

// Changes reads and acts on pull requests as a person (gateway.Git), for
// the API's changes and inbox (apichanges.go).
type Changes interface {
	Card(ctx context.Context, person, ns, repo string, n int) (changes.Card, error)
	Waiting(ctx context.Context, person string, limit int) ([]changes.Card, error)
	Approve(ctx context.Context, person, ns, repo string, n int) error
	Merge(ctx context.Context, person, ns, repo string, n int) error
	// WhenGreen has it merged for person once its build passed, or not.
	WhenGreen(ctx context.Context, person, ns, repo string, n int, on bool) error
	Diff(ctx context.Context, person, ns, repo string, n int) (string, error)
}

func cardArgs(r *http.Request) (ns, repo string, n int, ok bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	return r.PathValue("ns"), r.PathValue("repo"), n, err == nil && n > 0
}

// record says in the feed that it was done here; the Git server's own event
// records the review and the merge themselves.
func (s *Server) record(r *http.Request, ns, repo string, n int, person, title string) {
	if s.Events != nil {
		s.Events.Record(r.Context(), events.Event{Source: events.SourceHome, Kind: events.KindPRUpdated, Status: events.StatusOK,
			Unit: ns, Repo: repo, PR: n, Actor: person, Audience: events.AudienceMembers, Title: title})
	}
}

// mergeSoon merges what was just approved. The approval starts checks
// (garrison/approval is posted again within seconds), so a refusal for
// missing approvals or checks is tried again for a while.
func (s *Server) mergeSoon(ctx context.Context, person, ns, repo string, n int) error {
	wait := s.MergeWait
	if wait == 0 {
		wait = 40 * time.Second
	}
	step := min(2*time.Second, wait/10)
	deadline := time.Now().Add(wait)
	for {
		err := s.Changes.Merge(ctx, person, ns, repo, n)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		m := err.Error()
		if !strings.Contains(m, "approval(s)") && !strings.Contains(m, "the check ") {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(step):
		}
	}
}
