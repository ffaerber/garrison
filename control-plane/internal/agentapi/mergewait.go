package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// Merge when green: an agent calls merge_change once, right after it
// proposed. While the change's checks still run, the call waits for them, as
// most builds take a minute or two, and the agent goes on in the same turn.
// If they take longer, the turn may end: this service goes on asking, merges
// once they passed, and wakes the chat's agent with how it ended. Agents
// slept and asked again until their tool calls ran out, or ended their turn
// and left a finished change unmerged.

var (
	// mergeInCall is how long the call itself waits; mergeFor how long the
	// change is waited for in all; mergeEvery how often it is asked again.
	mergeInCall = 5 * time.Minute
	mergeFor    = 45 * time.Minute
	mergeEvery  = 10 * time.Second
)

// MergeWaits keeps which merges wait, so that a restart does not lose one
// without a word (events.Postgres).
type MergeWaits interface {
	AddMergeWait(ctx context.Context, w events.MergeWait) error
	DeleteMergeWait(ctx context.Context, key string) error
	MergeWaits(ctx context.Context) ([]events.MergeWait, error)
}

// stillRuns tells whether the gateway refused a merge only because the
// change's checks have not ended, and at which commit.
func stillRuns(answer string, isErr bool) (at string, ok bool) {
	if !isErr || !strings.Contains(answer, gateway.ChecksRun) {
		return "", false
	}
	if m := atCommit.FindStringSubmatch(answer); m != nil {
		at = m[1]
	}
	return at, true
}

var atCommit = regexp.MustCompile(` on ([0-9a-f]{12})\b`)

// mergeWhenGreen answers merge_change for c: try asks the gateway once.
func (s *Server) mergeWhenGreen(ctx context.Context, c sandbox.Caller, args json.RawMessage, try func(context.Context) (string, bool)) (string, bool) {
	text, isErr := try(ctx)
	first, wait := stillRuns(text, isErr)
	if !wait {
		return text, isErr
	}
	var in struct {
		Unit   string `json:"unit"`
		Repo   string `json:"repo"`
		Number int    `json:"number"`
	}
	json.Unmarshal(args, &in)
	what := fmt.Sprintf("%s/%s#%d", in.Unit, in.Repo, in.Number)
	started := time.Now()
	inCall := started.Add(mergeInCall)
	if !c.Run.Ends.IsZero() {
		// Time is left for the agent to answer, and for the one that asked it.
		if end := c.Run.Ends.Add(-AnswerMargin); end.Before(inCall) {
			inCall = end
		}
	}
	// again asks until the checks ended or until passed; done: they ended.
	again := func(ctx context.Context, until time.Time) (done bool) {
		for time.Now().Before(until) {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(mergeEvery):
			}
			text, isErr = try(ctx)
			at, wait := stillRuns(text, isErr)
			if !wait {
				return ctx.Err() == nil
			}
			if first != "" && at != "" && at != first {
				// Another commit than the one the agent asked to merge.
				text, isErr = fmt.Sprintf("%s changed while its checks ran (%s, before %s), so it was not merged: read it again, and merge it if it is right", what, at, first), true
				return true
			}
		}
		return false
	}
	if again(ctx, inCall) {
		return text, isErr
	}
	if ctx.Err() != nil {
		return "error: the turn ended", true // stopped: nothing goes on for it
	}

	key := what + "@" + first
	if _, waits := s.merging.LoadOrStore(key, true); waits {
		return what + " is merged once its checks pass: Garrison waits for them already. Do not ask again.", false
	}
	w := events.MergeWait{Key: key, Unit: in.Unit, Person: c.Person, Agent: c.Agent, Chat: c.Chat, Change: what, At: started}
	bg := context.WithoutCancel(ctx)
	if s.MergeWaits != nil {
		if err := s.MergeWaits.AddMergeWait(bg, w); err != nil {
			log.Printf("agents: %s: waiting to merge: %v", what, err)
		}
	}
	go func() {
		defer s.merging.Delete(key)
		done := again(bg, started.Add(mergeFor))
		if s.stopping.Load() && !done {
			return // the next start tells it (ReportMergeWaits)
		}
		if s.MergeWaits != nil {
			if err := s.MergeWaits.DeleteMergeWait(bg, key); err != nil {
				log.Printf("agents: %s: waited to merge: %v", what, err)
			}
		}
		if !done {
			text, isErr = fmt.Sprintf("its checks have not ended within %s", mergeFor), true
		}
		log.Printf("agents: %s: %s: %s, merged when green: %v", c.Person, c.Agent, what, !isErr)
		s.knows(text, isErr)
		if !isErr {
			s.followed(c, text)
		}
		s.mergeEnded(c, what, text, isErr)
	}()
	return fmt.Sprintf("The checks of %s still run. Garrison waits for them now, merges it as soon as they pass, and then starts a new turn in this chat to go on. Do not wait, and do not ask again: do what does not need the merge, then say so and end your turn.", what), false
}

// mergeEnded goes on after a merge that waited: the chat's agent gets a
// turn with how it ended. Where none can begin, what went wrong is posted;
// what was merged is said by the follow-ups (Followups).
func (s *Server) mergeEnded(c sandbox.Caller, what, text string, failed bool) {
	how := "is merged now, as its checks passed"
	if failed {
		how = "was not merged"
	}
	if s.wakes(c) {
		s.wake(c, what+", which waited", fmt.Sprintf("%s, which %s was to merge once its checks passed, %s:\n\n%s", what, c.Agent, how, text))
		return
	}
	if failed && s.Poster != nil {
		s.post(c.Agent, c.Chat, fmt.Sprintf("%s, which I was to merge for %s once its checks passed, %s: %s", what, c.Person, how, text))
	}
}

// post says text as agent in chat, if it is one of the app's, else in the
// feed of the agent's unit.
func (s *Server) post(agent, chat, text string) {
	p := gateway.Post{Agent: agent, Text: text}
	if strings.HasPrefix(chat, AppChatPrefix) {
		p.Channel = chat
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := s.Poster.Post(ctx, p); err != nil {
		log.Printf("agents: %s: post: %v", agent, err)
	}
}

// ReportMergeWaits tells the people whose merges waited when the service
// stopped: it cannot go on with them, as a run's note of who asked is kept nowhere.
func (s *Server) ReportMergeWaits(ctx context.Context) {
	if s.MergeWaits == nil || s.Poster == nil {
		return
	}
	started := time.Now()
	var list []events.MergeWait
	for try := 0; ; try++ {
		var err error
		if list, err = s.MergeWaits.MergeWaits(ctx); err == nil {
			break
		}
		if try == 120 {
			log.Printf("agents: merges that waited: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	for _, w := range list {
		if w.At.After(started) {
			continue // this start's own
		}
		s.post(w.Agent, w.Chat, fmt.Sprintf("Garrison restarted while I waited to merge %s once its checks passed, so it may not be merged. Ask me to go on with it.", w.Change))
		if err := s.MergeWaits.DeleteMergeWait(ctx, w.Key); err != nil {
			log.Printf("agents: merges that waited: %v", err)
		}
	}
}
