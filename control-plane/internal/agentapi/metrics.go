package agentapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// The live expectations of docs/ideas.md ("Evals", way 3): what holds of
// every turn, whatever was asked, checked on real turns as they end and
// counted per agent and model. Prometheus scrapes them from /metrics; a
// rate that rises after a merge of garrison/config is the alert
// AgentTurnProblems (garrison/prometheus/alerts.yml).

// The problems a turn can end with.
const (
	ProblemNoAnswer  = "no_answer" // it ended without a word for the person
	ProblemAnnounced = "announced" // it ended saying what it would do next, and did not
	ProblemStuck     = "stuck"     // it ended "Status: stuck"
	ProblemLoop      = "loop"      // it called the same tool the same failing way, and was stopped
	ProblemToolCap   = "tool_cap"  // it used all its tool calls
	ProblemTimeout   = "timeout"   // it ran out of its time
	ProblemError     = "error"     // the LLM or its sandbox failed
)

// Problems lists them, in the order /metrics shows them.
var Problems = []string{ProblemNoAnswer, ProblemAnnounced, ProblemStuck, ProblemLoop, ProblemToolCap, ProblemTimeout, ProblemError}

// turnEnd is what is known of a turn when it ends.
type turnEnd struct {
	Err            error
	Ctx            error  // its context's error, if it ended
	Answer         string // what the model wrote, without the cards added after
	Looped, Capped bool
}

// problems are those a turn ended with; none for a turn the person stopped.
func (e turnEnd) problems() []string {
	switch {
	case e.Looped:
		return []string{ProblemLoop}
	case e.Capped:
		return []string{ProblemToolCap}
	case errors.Is(e.Ctx, context.DeadlineExceeded) || errors.Is(e.Err, context.DeadlineExceeded):
		return []string{ProblemTimeout}
	case errors.Is(e.Ctx, context.Canceled) || errors.Is(e.Err, context.Canceled):
		return nil // stopped by the person, or the service stopping
	case e.Err != nil:
		return []string{ProblemError}
	}
	answer := strings.TrimSpace(e.Answer)
	if answer == "" {
		return []string{ProblemNoAnswer}
	}
	var out []string
	if announces(answer) {
		out = append(out, ProblemAnnounced)
	}
	if stuckStatus.MatchString(answer) {
		out = append(out, ProblemStuck)
	}
	return out
}

// stuckStatus is an asked agent's last line saying it got nowhere.
var stuckStatus = regexp.MustCompile(`(?im)^\W*status:\W*stuck\b`)

// announcement starts a paragraph that says what comes next.
var announcement = regexp.MustCompile(`(?i)^(now,? |next,? |first,? |ok(ay)?,? |great,? |alright,? )?(let me|let's|i'll|i will|i'm going to|i am going to|i need to|going to)\b`)

// announces tells whether an answer ends with a paragraph announcing what
// it would do, with nothing done after: "Let me check the logs:". A
// promise to the person ("I'll tell you when it is merged.") is none, so
// only one that ends in a colon or an ellipsis counts, or starts "let me".
func announces(answer string) bool {
	paras := strings.Split(strings.TrimSpace(answer), "\n\n")
	last := strings.TrimSpace(paras[len(paras)-1])
	if last == "" || strings.Contains(last, "?") || len(last) > 400 {
		return false
	}
	m := announcement.FindStringSubmatch(last)
	if m == nil {
		return false
	}
	verb, rest := strings.ToLower(m[3]), strings.ToLower(last[len(m[0]):])
	if verb == "let me" && strings.HasPrefix(strings.TrimSpace(rest), "know") {
		return false // "Let me know if …": the person's to answer
	}
	return verb == "let me" || verb == "let's" ||
		strings.HasSuffix(last, ":") || strings.HasSuffix(last, "…") || strings.HasSuffix(last, "...")
}

// turnMetrics count the turns and their problems.
type turnMetrics struct {
	mu       sync.Mutex
	turns    map[[2]string]int // agent, model
	problems map[[3]string]int // agent, model, problem
}

// count records a turn's end.
func (m *turnMetrics) count(agent, model string, problems []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turns == nil {
		m.turns, m.problems = map[[2]string]int{}, map[[3]string]int{}
	}
	m.turns[[2]string{agent, model}]++
	for _, p := range problems {
		m.problems[[3]string{agent, model, p}]++
	}
}

// text is the counts in Prometheus's text format. Every problem of every
// agent and model seen shows, 0 if none, so a rate starts from 0.
func (m *turnMetrics) text() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([][2]string, 0, len(m.turns))
	for k := range m.turns {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+"\x00"+keys[i][1] < keys[j][0]+"\x00"+keys[j][1] })
	var b strings.Builder
	b.WriteString("# HELP garrison_agent_turns_total Agents' turns that ended, by agent and model.\n# TYPE garrison_agent_turns_total counter\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "garrison_agent_turns_total{agent=%q,model=%q} %d\n", k[0], k[1], m.turns[k])
	}
	b.WriteString("# HELP garrison_agent_turn_problems_total Agents' turns that ended with a problem: no_answer, announced, stuck, loop, tool_cap, timeout or error.\n# TYPE garrison_agent_turn_problems_total counter\n")
	for _, k := range keys {
		for _, p := range Problems {
			fmt.Fprintf(&b, "garrison_agent_turn_problems_total{agent=%q,model=%q,problem=%q} %d\n", k[0], k[1], p, m.problems[[3]string{k[0], k[1], p}])
		}
	}
	return b.String()
}

// metrics serves the counts, for Prometheus.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	w.Write([]byte(s.turnCounts.text()))
}
