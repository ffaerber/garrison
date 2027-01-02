package agentapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/sandbox"
)

// Following a change: an agent's change of an app is followed until it runs.
// If its build fails, before or after the merge, or its deploy, or the app
// keeps failing once it is deployed, the agent gets a new turn with that and
// mends it. Such a failure was only in the feed: a person merged a change
// whose build had failed, and an app that crashed as it started stayed so
// until someone asked.

var (
	followEvery = 15 * time.Second
	// followFor is how long a change is followed in all, followOnce how
	// long after it was deployed: a crash loop raises its alert in minutes.
	followFor  = 6 * time.Hour
	followOnce = 15 * time.Minute
)

// The answers of the tools that proposed or merged a change of a repo.
var (
	proposedNote = regexp.MustCompile(`^(?:Change|Opened change) ([a-z0-9-]+)/([A-Za-z0-9._-]+)#(\d+)\b`)
	mergedNote   = regexp.MustCompile(`^Merged ([a-z0-9-]+)/([A-Za-z0-9._-]+)#(\d+) into `)
	deployedNote = regexp.MustCompile(` ([a-z0-9-]+)/([a-z0-9-]+)@(\S+) at `)
)

// followed is what answer, a tool's, proposed or merged for c: it is
// followed from now on, if a turn could go on with it.
func (s *Server) followed(c sandbox.Caller, answer string) {
	m := proposedNote.FindStringSubmatch(answer)
	if m == nil {
		m = mergedNote.FindStringSubmatch(answer)
	}
	if m == nil || s.Git == nil || s.Feed == nil || !s.wakes(c) {
		return
	}
	n, _ := strconv.ParseInt(m[3], 10, 64)
	key := fmt.Sprintf("%s/%s#%s", m[1], m[2], m[3])
	// The newest caller goes on with it: a woken turn counts as such.
	if _, on := s.following.Swap(key, &c); on {
		return
	}
	go func() {
		defer s.following.Delete(key)
		ctx, cancel := context.WithTimeout(context.Background(), followFor)
		defer cancel()
		s.follow(ctx, key, m[1], m[2], n)
	}()
}

// knows notes that an agent was told of what failed at a commit: it is not
// woken with the same again.
func (s *Server) knows(answer string, failed bool) {
	if failed && strings.Contains(answer, gitserver.Failure) {
		if m := atCommit.FindStringSubmatch(answer); m != nil {
			s.told.Store(m[1], true)
		}
	}
}

// follow watches the feed for what fails of change n of unit/repo. Of a
// change to a unit's config that is the deploy of the apps whose stack
// files it writes.
func (s *Server) follow(ctx context.Context, key, unit, repo string, n int64) {
	var after int64
	if es, err := s.Feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Limit: 1}); err == nil && len(es) > 0 {
		after = max(es[0].ID-50, 0) // a build may have failed as this began
	}
	var stacks []string // <app> <environment>, where it was deployed
	var last time.Time  // when it was deployed
	var files []string  // of a config: the apps whose stack files it changes
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(followEvery):
		}
		ch, err := s.Git.Git.Change(ctx, unit, repo, n)
		if errors.Is(err, gitserver.ErrNotFound) {
			return
		} else if err != nil {
			continue
		}
		if ch.State == gitserver.Closed {
			return
		}
		commits := []string{ch.HeadSHA}
		if ch.Merged != nil {
			commits = []string{ch.Merged.Commit}
		}
		if repo == gateway.ConfigRepo {
			// An app's deploy names its code's commit, not the config's.
			if ch.Merged == nil {
				continue
			}
			if files == nil {
				if files, err = s.stacksOf(ctx, unit, n); err != nil {
					continue
				}
				if len(files) == 0 {
					return // nothing to deploy
				}
			}
		}
		es, err := s.Feed.List(ctx, events.Query{Visibility: events.Visibility{All: true}, Unit: unit, After: after,
			Kinds: []string{events.KindPipeline, events.KindDeploy, events.KindAlert}, Limit: 200})
		if err != nil {
			continue
		}
		slices.Reverse(es) // oldest first
		for _, e := range es {
			after = max(after, e.ID)
			ours := e.Repo == repo && e.Commit != "" && slices.Contains(commits, e.Commit)
			if repo == gateway.ConfigRepo {
				ours = e.Kind == events.KindDeploy && e.At.After(ch.Merged.At) && slices.ContainsFunc(files, func(app string) bool { return strings.Contains(e.Title, " "+unit+"/"+app+"@") })
			}
			switch {
			case ours && e.Kind == events.KindDeploy && e.Status == events.StatusOK && repo == gateway.ConfigRepo:
				last = time.Now()
				continue
			case ours && e.Kind == events.KindDeploy && e.Status == events.StatusOK:
				if m := deployedNote.FindStringSubmatch(e.Title); m != nil {
					stacks, last = append(stacks, m[2]+" "+m[3]), time.Now()
				}
				continue
			case e.Status != events.StatusFailed:
				continue
			case e.Kind == events.KindAlert:
				ours = slices.ContainsFunc(stacks, func(st string) bool {
					app, env, _ := strings.Cut(st, " ")
					return alertOf(e.Detail, app, env)
				})
			}
			if ours && !s.failedChange(ctx, key, unit, repo, n, ch, e) {
				return
			}
		}
		if !last.IsZero() && time.Since(last) > followOnce {
			return // it runs
		}
	}
}

// stacksOf are the apps whose stack files change n of unit's config writes.
func (s *Server) stacksOf(ctx context.Context, unit string, n int64) ([]string, error) {
	fs, err := s.Git.Git.ChangeFiles(ctx, unit, gateway.ConfigRepo, n)
	if err != nil {
		return nil, err
	}
	apps := []string{}
	for _, f := range fs {
		if app, ok := strings.CutPrefix(f.Path, "stacks/"); ok && strings.HasSuffix(app, ".yaml") {
			apps = append(apps, strings.TrimSuffix(app, ".yaml"))
		}
	}
	return apps, nil
}

// alertOf tells whether an alert's labels name the app's environment.
func alertOf(detail, app, env string) bool {
	has := func(k, v string) bool {
		return regexp.MustCompile(`(?m)\b` + k + `\s*[:=]\s*"?` + regexp.QuoteMeta(v) + `"?\s*$`).MatchString(detail)
	}
	return has("app", app) && has("environment", env)
}

// failedChange wakes the agent with e, a failure of its change; false when
// nothing more is to be followed.
func (s *Server) failedChange(ctx context.Context, key, unit, repo string, n int64, ch *gitserver.ChangeOut, e events.Event) bool {
	short := e.Commit[:min(12, len(e.Commit))]
	if repo == gateway.ConfigRepo {
		short = e.Key + e.Title // the same commit may fail again with another stack file
	}
	if e.Kind != events.KindAlert {
		if _, known := s.told.LoadOrStore(short, true); known {
			return true
		}
	}
	who := func() *sandbox.Caller {
		v, _ := s.following.Load(key)
		c, _ := v.(*sandbox.Caller)
		return c
	}
	id, _ := appChannelID(who().Chat)
	// Not into a turn that runs: it may be mending it already.
	for s.chatBusy(id) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(followEvery):
		}
	}
	if now, err := s.Git.Git.Change(ctx, unit, repo, n); err == nil && ch.Merged == nil && now.HeadSHA != ch.HeadSHA {
		return true // pushed again since: its own build says
	}
	of := who()
	c := *of
	if !s.wakes(c) {
		if s.Poster != nil {
			s.post(c.Agent, c.Chat, fmt.Sprintf("%s failed: %s. I have tried to mend it as often as I may without a word from you. Ask me to go on.", key, e.Title))
		}
		return false
	}
	what, then := "Its build failed", "Read why with build_log (the tests may pass in your workspace and still fail in the image), and mend it on the same branch, which updates the same pull request."
	switch {
	case e.Kind == events.KindDeploy:
		what, then = "It is merged, but deploying it failed", "Read why (stack_status, service_logs), and propose the fix."
	case e.Kind == events.KindAlert:
		what, then = "It is merged and deployed, but the app does not run as it should since", "Read why (stack_status, service_logs), and propose the fix."
	case ch.Merged != nil:
		what, then = "It is merged, but the build of the merge failed, so it is not deployed", "Read why with build_log, and propose the fix as a new pull request."
	}
	news := fmt.Sprintf("Something went wrong with %s (%s), which %s proposed for %s. %s: %s", key, ch.Title, c.Agent, c.Person, what, e.Title)
	if d := strings.TrimSpace(e.Detail); d != "" {
		news += "\n\n" + shorten(d, 1500)
	}
	log.Printf("agents: %s: %s: %s", c.Person, key, e.Title)
	s.wake(c, "what failed of "+key, news+"\n\n"+then)
	c.Run.Woken++ // counted also if the woken turn proposes nothing
	s.following.CompareAndSwap(key, of, &c)
	return true
}

// chatBusy tells whether a turn runs in the app's chat id.
func (s *Server) chatBusy(id int64) bool {
	s.appRuns.mu.Lock()
	defer s.appRuns.mu.Unlock()
	return s.appRuns.runs[id] != nil
}
