package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// MaxChain is how many agents one run may hold: the one a person asked,
// and those it asks in turn.
const MaxChain = 3

// MaxAsks is how often one turn may ask the same agent: once, and twice
// again with a sharper task when its answer was not enough.
const MaxAsks = 3

// Statuses an asked agent ends its answer with.
const (
	StatusDone    = "done"
	StatusPartial = "partial"
	StatusStuck   = "stuck"
)

// statusLine is the asked agent's last line on how far it got, e.g.
// "Status: stuck: no page on the topic would load".
var statusLine = regexp.MustCompile(`(?im)^[\s*_>-]*status[*_]*\s*:[*_\s]*(done|partial|stuck)\b[*_]*\s*[:,.\x{2013}\x{2014}-]?\s*(.*)$`)

// Outcome is how far an asked agent got, by its own last status line: done,
// partial or stuck, and why. Status is "" when it gave none.
type Outcome struct {
	Status, Why string
}

// outcomeOf reads the last status line of an answer.
func outcomeOf(answer string) Outcome {
	all := statusLine.FindAllStringSubmatch(answer, -1)
	if len(all) == 0 {
		return Outcome{}
	}
	m := all[len(all)-1]
	return Outcome{Status: strings.ToLower(m[1]), Why: strings.TrimSpace(strings.Trim(m[2], "*_ "))}
}

// runsChain finds the chain named in a task: "Run the chain news-page: ...".
var runsChain = regexp.MustCompile(`(?i)\brun the chain ([a-z0-9][a-z0-9-]*[a-z0-9])\b`)

// follow(run, lead, task): a run that follows no chain yet follows the one
// task names ("Run the chain <name>: ...", the commander's hand-over to its
// lead), and is held to that chain's merge, as a routine's run is: the media
// scenario's coder merged the updates of software-updates (merge: review)
// in a unit whose agents decide, as nothing told the gateway of the chain.
func follow(run *sandbox.Run, lead *agents.Agent, task string) {
	if run.Follows != "" {
		return
	}
	run.Follows = chainNamed(task)
	if run.Follows == "" || run.Merge != "" {
		return
	}
	run.Merge = agents.MergeReview
	for _, c := range lead.Chains {
		if c.Name == run.Follows {
			run.Merge = c.MergeMode()
		}
	}
}

// chainNamed is the chain a task says to run, "" if it names none.
func chainNamed(task string) string {
	if m := runsChain.FindStringSubmatch(task); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// notItsLead says why target is not the one to ask when task has a chain
// run that another agent leads; "" if it is. The lead alone has the chain's
// steps in the order they belong: the commander once had the coder run
// software-updates, whose sentry decides what is updated.
func notItsLead(asker, target agents.Agent, run sandbox.Run, task string) string {
	name := chainNamed(task)
	if name == "" || run.Follows != "" {
		return ""
	}
	for _, c := range slices.Concat(asker.Chains, target.Chains) {
		if c.Name == name && c.Lead != target.Name && c.Lead != asker.Name {
			return fmt.Sprintf("not done: the chain %s is run by its lead, %s, who asks %s for its step. Ask %s with this same task; %s was not asked.", name, c.Lead, target.Name, c.Lead, target.Name)
		}
	}
	return ""
}

// statusAsk is what the asked agent is told about its last line.
const statusAsk = "End your answer with one line on how far you got: \"Status: done\", \"Status: partial: <what is missing>\" or \"Status: stuck: <what blocked you, e.g. no results, a page that would not load, an unclear task, a tool or right you lack>\". Be honest: whoever asked you decides by it whether to ask again."

// retryHint is said to the asker after an answer that is not done: ask once
// more, sharper, while it may; else answer with what it has.
func retryHint(target string, o Outcome, n int) string {
	if o.Status == "" || o.Status == StatusDone {
		return ""
	}
	if n >= MaxAsks {
		return fmt.Sprintf("\n\n%s did not finish (%s), and you asked it %d times this turn, the most there may be. Answer with what you have and say plainly what is missing.", target, o.Status, n)
	}
	left := MaxAsks - n
	return fmt.Sprintf("\n\n%s did not finish (%s). If its answer is not enough, ask it once more with a sharper task: say what this answer lacked, and change what blocked it (other sources or ways, a narrower scope, a clearer format in done_when). Do not repeat the same task. You may ask it %d more time(s) this turn; otherwise answer with what you have and say what is missing.", target, o.Status, left)
}

// Poster says what no message waits for: into a person's chat, or a unit's
// feed (AppPoster).
type Poster interface {
	Post(ctx context.Context, p gateway.Post) (gateway.Posted, error)
	// Thread is a chat after a message, oldest first.
	Thread(ctx context.Context, channel, message string) ([]gateway.ThreadMessage, error)
	// UnitChannel is the address of a unit's page in the app.
	UnitChannel(ctx context.Context, unit string) (string, error)
}

// GatewayPoster reads unit.md through the gateway (unitmd.go).
type GatewayPoster struct {
	URL        string // the gateway, e.g. http://gateway:8080
	ServiceKey string
	HTTP       *http.Client
}

func (g *GatewayPoster) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// collect gathers an asked agent's answer, showing its progress, line by
// line under its name, to whoever waits.
type collect struct {
	mu     sync.Mutex
	show   func(string)
	prefix string
	inLine bool
	text   strings.Builder
}

func (c *collect) reasoning(s string) {
	if c.show == nil || s == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, line := range strings.SplitAfter(s, "\n") {
		if line == "" {
			continue
		}
		if !c.inLine {
			b.WriteString(c.prefix)
		}
		b.WriteString(line)
		c.inLine = !strings.HasSuffix(line, "\n")
	}
	c.show(b.String())
}

func (c *collect) content(s string) {
	c.mu.Lock()
	c.text.WriteString(s)
	c.mu.Unlock()
}

// step: the text so far was a step before a tool call. It shows as
// progress; the answer is the last message alone.
func (c *collect) step() {
	c.mu.Lock()
	t := strings.TrimSpace(c.text.String())
	c.text.Reset()
	c.mu.Unlock()
	if t != "" {
		c.reasoning(t + "\n")
	}
}

func (c *collect) answer() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.text.String())
}

// askSpec is the tool ask_agent, for an agent that may ask others.
func askSpec(a agents.Agent) toolSpec {
	agent := map[string]any{"type": "string", "enum": a.Asks, "description": "the agent to ask; it works in your unit"}
	if a.AsksAny() {
		agent = map[string]any{"type": "string", "description": "the agent to ask, by name as find_agents lists it; it works in your unit. For one working in another unit: <unit>/<agent>"}
	}
	return toolSpec{
		Name:        "ask_agent",
		Description: fmt.Sprintf("Hands work to another agent and returns its answer, which ends with its status: done, partial or stuck, and why. It works for the same person, with its own tools and rights, in a workspace of its own. If it is partial or stuck, you may ask it again with a sharper task, up to %d times in all per turn. mode says how: answer, you wait for its answer in this turn (a question, a quick task); hand_over, it works on after this turn: from a person's chat in the app, it starts their own chat with that agent, where they go on with it (work with back and forth); from a routine, its answer goes into the unit's feed.", MaxAsks),
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent":     agent,
				"task":      map[string]any{"type": "string", "description": "what it should do, with what it needs to know, e.g. the repo and branch"},
				"limits":    map[string]any{"type": "string", "description": "what bounds it: what not to do, how far to go"},
				"done_when": map[string]any{"type": "string", "description": "what a good answer looks like"},
				"mode":      map[string]any{"type": "string", "enum": []string{"answer", "hand_over"}, "description": "answer: wait for its answer now; hand_over: it goes on after this turn, in the person's own chat with it in the app (from a routine: its answer goes into the unit's feed)"},
			},
			"required":             []string{"agent", "task", "done_when", "mode"},
			"additionalProperties": false,
		},
	}
}

// askAgent runs ask_agent for the sandbox c: a turn of the asked agent, for
// the same person, in its own sandbox of the same chat.
func (s *Server) askAgent(ctx context.Context, c sandbox.Caller, raw json.RawMessage) (string, bool) {
	var in struct {
		Agent      string `json:"agent"`
		Task       string `json:"task"`
		Limits     string `json:"limits"`
		DoneWhen   string `json:"done_when"`
		Mode       string `json:"mode"`
		Background bool   `json:"background"` // the old way to say hand_over
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Task) == "" {
		return "error: ask_agent needs agent, task, done_when and mode", true
	}
	// A choice the model must make: a flag it could leave out was left out
	// even when the person asked for a hand-over, and the agent answered
	// into the same chat instead of starting the person's own with it.
	switch {
	case in.Mode == "hand_over":
		in.Background = true
	case in.Mode == "answer", in.Mode == "" && in.Background:
	case in.Mode == "":
		return "error: ask_agent needs mode: answer (wait for its answer now) or hand_over (it goes on with the person in their own chat with it); call it again with one", true
	default:
		return fmt.Sprintf("error: mode %q: answer or hand_over", in.Mode), true
	}
	asker, ok, err := s.Agents.Get(ctx, c.Agent)
	if err != nil || !ok {
		return "error: cannot read your own agent folder", true
	}
	id := instance(in.Agent, asker.Unit)
	switch {
	case !asker.MayAsk(id):
		if asker.AsksAny() {
			return "not allowed: you do not ask yourself", true
		}
		return fmt.Sprintf("not allowed: you may ask only %s (agents in your agent.yaml)", strings.Join(asker.Asks, ", ")), true
	case inChain(c.Run.Chain, agents.NameOf(id)):
		return fmt.Sprintf("not allowed: %s is already part of this run (%s); it cannot be asked again", agents.NameOf(id), strings.Join(c.Run.Chain, " → ")), true
	case len(c.Run.Chain) >= MaxChain:
		return fmt.Sprintf("not allowed: this run already holds %d agents (%s), the most there may be; do it yourself or answer with what you have", len(c.Run.Chain), strings.Join(c.Run.Chain, " → ")), true
	}
	target, ok, err := s.Agents.Get(ctx, id)
	if err != nil {
		return "error: " + err.Error(), true
	}
	if !ok {
		return "error: there is no agent " + id, true
	}
	who := c.Person
	if why, err := s.mayAnswer(ctx, c, target); err != nil {
		return "error: " + err.Error(), true
	} else if why != "" {
		log.Printf("agents: %s: %s may not ask %s: %s", who, c.Agent, target.ID(), why)
		return "not allowed: " + why, true
	}
	if which := s.whichUnit(c, asker.Unit, in.Agent); which != "" {
		return which, true
	}
	if its := s.itsUnit(ctx, c, asker.Unit, target); its != "" {
		return its, true
	}
	if which := s.whichApp(ctx, c, asker.Unit, target.Unit); which != "" {
		return which, true
	}
	if why := notItsLead(asker, target, c.Run, in.Task); why != "" {
		return why, true
	}
	n := c.Run.Asks.Add(target.ID())
	if n > MaxAsks {
		return fmt.Sprintf("not allowed: you asked %s %d times this turn already, the most there may be. Answer with what you have and say plainly what is missing.", target.ID(), MaxAsks), true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s asks you, working for %s", c.Agent, who)
	if c.Run.Unattended {
		b.WriteString(" with nobody watching")
	}
	fmt.Fprintf(&b, ".\n\nTask: %s\n", strings.TrimSpace(in.Task))
	if strings.TrimSpace(in.Limits) != "" {
		fmt.Fprintf(&b, "Limits: %s\n", strings.TrimSpace(in.Limits))
	}
	// A chain handed to its lead: which of its steps run only sometimes,
	// and what it ends with, in the task, where the lead does not pass
	// them over.
	if name := chainNamed(in.Task); name != "" {
		for _, ch := range target.Chains {
			if ch.Name != name || ch.Lead != target.Name {
				continue
			}
			for _, more := range []string{ch.Conditions(), ch.Ending()} {
				if more != "" {
					fmt.Fprintf(&b, "%s\n", more)
				}
			}
		}
	}
	if strings.TrimSpace(in.DoneWhen) != "" {
		fmt.Fprintf(&b, "A good answer: %s\n", strings.TrimSpace(in.DoneWhen))
	}
	fmt.Fprintf(&b, "\nYour last message is your answer; %s gets it word for word. %s", c.Agent, statusAsk)
	text := b.String()
	msg := func(bool) (string, []sandbox.Image) { return text, nil }
	run := sandbox.Run{
		Note: c.Note, StartedBy: "agent " + c.Agent, Chain: append(slices.Clone(c.Run.Chain), target.ID()),
		Unattended: c.Run.Unattended, Owner: c.Run.Owner, Admin: c.Run.Admin, Merge: c.Run.Merge, Answered: c.Run.Answered,
		Follows: c.Run.Follows, Parent: c.Run.Trace, Woken: c.Run.Woken,
	}
	follow(&run, &target, in.Task)
	// What a chain leaves for a person stays theirs for the rest of the
	// turn: once software-updates (merge: review) had come back, the
	// commander asked the coder, outside the chain, to merge its changes.
	if run.Merge == "" {
		run.Merge = c.Run.Asks.Held()
	}
	c.Run.Asks.Hold(run.Merge)
	key := c.Chat + "\x00" + target.ID()
	log.Printf("agents: %s: %s asks %s (%s)", who, c.Agent, target.ID(), strings.Join(run.Chain, " → "))
	// The feed shows the hand-off to the asked agent's unit and to the
	// person, and how it ended.
	asked := "asked"
	if n > 1 {
		asked = fmt.Sprintf("asked again (%d. time)", n)
	}
	ev := events.Event{Source: events.SourceAgents, Kind: events.KindAsk, Status: events.StatusRunning,
		Unit: target.Unit, Audience: events.AudienceMembers, Actor: who, Agent: target.ID(), StartedBy: "agent " + c.Agent,
		Title: fmt.Sprintf("%s %s %s, for %s: %s", c.Agent, asked, target.ID(), who, strings.TrimSpace(in.Task)),
		Key:   fmt.Sprintf("ask:%s:%s:%d", c.Agent, target.ID(), time.Now().UnixNano())}
	// record ends the hand-off in the feed and says whether it was a lesson:
	// done this time, after a miss earlier this turn.
	record := func(ctx context.Context, answer string, err error) (learnt bool) {
		o := outcomeOf(answer)
		miss := sandbox.Miss{}
		if err != nil {
			miss = sandbox.Miss{Status: "failed", Why: err.Error(), Task: in.Task}
		} else if o.Status == StatusPartial || o.Status == StatusStuck {
			miss = sandbox.Miss{Status: o.Status, Why: o.Why, Task: in.Task}
		}
		before, missed := c.Run.Asks.Answered(target.ID(), miss)
		learnt = missed && err == nil && o.Status == StatusDone
		if s.Events == nil {
			return learnt
		}
		ev.Status, ev.Detail = events.StatusOK, answer
		// The feed says when it did not finish, so the lead's next ask,
		// and a person reading, see why.
		if miss.Status != "" && err == nil {
			ev.Title = strings.TrimSuffix(ev.Title, ".") + " (" + o.Status + ")"
		}
		if err != nil {
			ev.Status, ev.Detail = events.StatusFailed, strings.TrimSpace(err.Error()+"\n\n"+answer)
		}
		s.Events.Record(ctx, ev)
		if learnt {
			s.Events.Record(ctx, lesson(ev, c.Agent, target.ID(), before, in.Task))
		}
		return learnt
	}
	if s.Events != nil {
		s.Events.Record(ctx, ev)
	}

	// From a chat in the app: the asked agent starts the person's own chat
	// with it there, private, and they go on in it.
	if in.Background && strings.HasPrefix(c.Chat, AppChatPrefix) && s.Chats != nil && !c.Run.Unattended {
		said := fmt.Sprintf("Handed over by %s: %s", c.Agent, strings.TrimSpace(in.Task))
		link, err := s.handOverInApp(context.WithoutCancel(ctx), c.Note, gateway.Person{Name: who, Admin: c.Run.Admin}, target, said, &handOver{Prompt: text, Run: run})
		if err != nil {
			return "not allowed: " + err.Error() + "; ask with mode answer, or tell the person whom to talk to", true
		}
		if s.Events != nil {
			ev.Status, ev.Detail = events.StatusOK, "In "+who+"'s chat with "+target.ID()+" in the app."
			s.Events.Record(ctx, ev)
		}
		return fmt.Sprintf("%s is working on it in %s's own chat with it in the app: %s. Tell the person to open that link: the work goes on there, with them. Do not wait for it.", target.ID(), who, link), false
	}
	if in.Background {
		// Nobody waits for it here (a routine): its answer goes into the
		// unit's feed when it is done.
		if s.Poster == nil {
			return "error: hand_over needs somewhere to post; ask with mode answer", true
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), s.turnTimeout(target))
			defer cancel()
			out := &collect{}
			_, err := s.sandboxTurn(ctx, run, c.Person, c.Chat, key, target, msg, out)
			answer := out.answer()
			// Posted on its own time: a turn that ran out of its own has
			// used ctx up, and what it got done is still to be said.
			pctx, done := context.WithTimeout(context.Background(), time.Minute)
			defer done()
			record(pctx, answer, err)
			if err != nil {
				answer = strings.TrimSpace(answer + "\n\nIt stopped: " + err.Error())
			}
			text := fmt.Sprintf("For %s, asked by %s:\n\n%s", who, c.Agent, answer)
			if _, err := s.Poster.Post(pctx, gateway.Post{Agent: target.ID(), Text: text}); err != nil {
				log.Printf("agents: %s: %s's answer for %s: %v", who, target.ID(), c.Agent, err)
			}
		}()
		return fmt.Sprintf("%s is working on it and will post its answer in the feed of %s. Do not wait for it.", target.ID(), target.Unit), false
	}

	out := &collect{show: c.Run.Show, prefix: "[" + target.ID() + "] "}
	if out.show != nil {
		out.show("\n")
	}
	// The asked agent works on its own time. The asker waits for it until
	// shortly before its own turn runs out: the commander waited on a
	// chain past its ten minutes, and the person read only that it had
	// stopped. Then the answer comes into the asker's chat once it is done.
	done := make(chan askEnded, 1)
	go func() {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.turnTimeout(target))
		defer cancel()
		_, err := s.sandboxTurn(tctx, run, c.Person, c.Chat, key, target, msg, out)
		done <- askEnded{out.answer(), err}
	}()
	later := func() (string, bool) {
		go s.answerLater(c, target, who, done, record)
		if s.wakes(c) {
			return fmt.Sprintf("%s is still working on it, and you wait no longer: its answer comes into this chat once it is done, and you then get a new turn with it, to check it and finish. Tell %s so, with what you know so far, and end your turn; do not wait for it.", target.ID(), c.Person), false
		}
		return fmt.Sprintf("%s is still working on it, and your turn is about to run out: its answer comes into this chat once it is done. Tell %s so, with what you know so far, and end your turn; do not wait for it. Nothing brings you back when it is done, so do not promise to merge or check anything then: say what is left for them to do or to ask.", target.ID(), c.Person), false
	}
	var wait <-chan time.Time
	if !c.Run.Ends.IsZero() {
		left := time.Until(c.Run.Ends) - AnswerMargin
		if left <= 0 {
			return later()
		}
		if s.wakes(c) {
			left = min(left, AskWait)
		}
		wait = time.After(left)
	}
	var r askEnded
	select {
	case r = <-done:
	case <-wait:
		return later()
	}
	answer, err := r.answer, r.err
	learnt := record(context.WithoutCancel(ctx), answer, err)
	if err != nil {
		return fmt.Sprintf("%s stopped: %v\nWhat it said before: %s", target.ID(), err, answer), true
	}
	if answer == "" {
		answer = "(no answer)"
	}
	hint := retryHint(target.ID(), outcomeOf(answer), n)
	if learnt && slices.Contains(asker.Tools, "propose_skill") {
		hint = fmt.Sprintf("\n\nAsking again with a sharper task helped. Once you have answered, propose_skill for %s (or yourself) with what the better task said, so that the next run does not hit the same gap.", agents.NameOf(target.ID()))
	}
	return target.ID() + " answers:\n" + answer + hint, false
}

// AnswerMargin is how long before its own turn runs out an asker stops
// waiting for the agent it asked, to tell the person.
const AnswerMargin = 2 * time.Minute

// AskWait is how long an asker that is woken by a late answer waits for it
// at most, however long its own turn: meanwhile the person cannot say
// anything in the chat.
var AskWait = 8 * time.Minute

// askEnded is how an asked agent's turn ended.
type askEnded struct {
	answer string
	err    error
}

// answerLater posts the answer of an agent that worked on after its asker
// stopped waiting: into the asker's chat in the app, else the unit's feed.
func (s *Server) answerLater(c sandbox.Caller, target agents.Agent, who string, done <-chan askEnded, record func(context.Context, string, error) bool) {
	r := <-done
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	record(ctx, r.answer, r.err)
	if s.Poster == nil {
		return
	}
	answer := strings.TrimSpace(r.answer)
	if r.err != nil {
		answer = strings.TrimSpace(answer + "\n\nIt stopped: " + r.err.Error())
	}
	post := gateway.Post{Agent: target.ID(), Text: fmt.Sprintf("%s, which %s asked for %s, is done:\n\n%s", target.ID(), c.Agent, who, answer)}
	if strings.HasPrefix(c.Chat, AppChatPrefix) {
		post.Channel = c.Chat
	}
	if _, err := s.Poster.Post(ctx, post); err != nil {
		log.Printf("agents: %s: %s's answer for %s, after it stopped waiting: %v", who, target.ID(), c.Agent, err)
	}
	if s.wakes(c) {
		s.wake(c, target.ID()+"'s answer", fmt.Sprintf("%s, which %s asked earlier in this chat, has finished after that turn ended. Its answer, which %s sees in the chat already, so do not repeat it:\n\n<answer from=%q>\n%s\n</answer>",
			target.ID(), c.Agent, who, target.ID(), answer))
	}
}

// MaxWakes is how many turns in a row late answers may begin in a chat
// before its person says something: agents do not keep each other going.
const MaxWakes = 3

// wakeEvery and wakeFor are how often, and how long, a late answer tries to
// begin its turn while the chat is busy with another.
var (
	wakeEvery = 10 * time.Second
	wakeFor   = time.Hour
)

// wakes tells whether a late answer for c begins a turn: in a person's chat
// in the app, not in a routine's run, and not too often in a row.
func (s *Server) wakes(c sandbox.Caller) bool {
	_, ok := appChannelID(c.Chat)
	return ok && s.Chats != nil && !c.Run.Unattended && c.Run.Woken < MaxWakes
}

// wake gives the agent of c's chat a new turn with news (what, for the log)
// that came after the turn it belongs to had ended: a late answer, a merge
// that waited. Nobody checked it otherwise, did what was left, or told the
// person how it ended. The run keeps what the asker's was held to (its
// chain's merge).
func (s *Server) wake(c sandbox.Caller, what, news string) {
	id, _ := appChannelID(c.Chat)
	ctx := context.Background()
	chat, found, err := s.Chats.ChatOf(ctx, id, c.Person)
	if err != nil || !found {
		log.Printf("agents: %s: chat %d: not woken with %s: found %v, %v", c.Person, id, what, found, err)
		return
	}
	run := c.Run
	run.Chain, run.Parent, run.Woken = []string{chat.Agent}, c.Run.Trace, c.Run.Woken+1
	prompt := fmt.Sprintf("This is Garrison, not %s, who has said nothing new. %s\n\nGo on where you stopped: check that what %s asked for is so, do what is left and is yours to do, and tell %s shortly how it stands. If nothing is left, say only that.",
		c.Person, news, c.Person, c.Person)
	for end := time.Now().Add(wakeFor); ; time.Sleep(wakeEvery) {
		_, status, err := s.startAppTurn(ctx, c.Note, gateway.Person{Name: c.Person, Admin: c.Run.Admin}, id, "", &handOver{Prompt: prompt, Run: run, Woken: true})
		if err == nil {
			log.Printf("agents: %s: %s: chat %d: goes on with %s", c.Person, chat.Agent, id, what)
			return
		}
		if status != http.StatusConflict || time.Now().After(end) {
			log.Printf("agents: %s: %s: chat %d: not woken with %s: %v", c.Person, chat.Agent, id, what, err)
			return
		}
	}
}

// lesson is what the feed keeps of an ask that helped: asker asked target
// again, sharper, after a miss, and this time it was done. ask is the
// hand-off's own event; before the miss and task the second task.
func lesson(ask events.Event, asker, target string, before sandbox.Miss, task string) events.Event {
	l := ask
	l.Kind, l.Status, l.Key = events.KindLesson, events.StatusOK, ask.Key+":lesson"
	why := before.Status
	if before.Why != "" {
		why += ": " + before.Why
	}
	l.Title = fmt.Sprintf("%s got %s to finish by asking again sharper; before, it was %s", asker, target, why)
	l.Detail = fmt.Sprintf("First task: %s\n\n%s was %s.\n\nThe task that worked: %s", strings.TrimSpace(before.Task), target, why, strings.TrimSpace(task))
	return l
}

// instance is the agent asked for as it works: in the unit named, as
// <unit>/<agent>, or else, by its name (or garrison/<name>), in ns.
func instance(id, ns string) string {
	if pre, name, ok := strings.Cut(id, "/"); ok && pre != agents.PlatformUnit {
		return pre + "/" + name
	}
	return ns + "/" + agents.NameOf(id)
}

// mayAnswer says why target may not work for the caller's person: one they
// may not use. "" if it may.
func (s *Server) mayAnswer(ctx context.Context, c sandbox.Caller, target agents.Agent) (string, error) {
	if s.Git != nil {
		person := gateway.Person{Name: c.Person, Admin: c.Run.Admin, Unattended: c.Run.Unattended, Owner: c.Run.Owner}
		if c.Run.Unattended {
			// Nobody is watching: the owner must be one who may use it.
			person = gateway.Person{Name: c.Run.Owner}
		}
		if ok, err := s.Git.CanUse(ctx, &target, person); err != nil {
			return "", err
		} else if !ok {
			return fmt.Sprintf("%s is for the people of %s, and %s is not one of them", target.ID(), target.Unit, person.Name), nil
		}
	}
	return "", nil
}

// notHandedOver is ask_agent's answer when the message calling it ends
// with a question to the person (askedBack); "" when it does not.
func notHandedOver(c sandbox.Caller) string {
	q := askedBack(c)
	if q == "" {
		return ""
	}
	return fmt.Sprintf("not handed over: what you wrote before this call ends with a question to %s (%q). Your text before a tool call is not shown to them: end your turn now with that question as your answer, so they see it and can answer; hand the work over once they have.", c.Person, q)
}

// askedBack is the question to the person that the message calling a tool
// ends with, or an earlier message of the turn ended with, in a person's
// chat in the app; "" if none did. The commander asked which app was meant
// and handed the work over in the same breath, before the person could
// say, also from a message of its own after the question (with suggest
// between): told only by its prompt to wait, it did not always. A question
// in passing ("What failed? Let me ask the sentry.") does not end the
// message, and goes on.
func askedBack(c sandbox.Caller) string {
	if c.Run.Unattended || !strings.HasPrefix(c.Chat, AppChatPrefix) {
		return ""
	}
	if q := question(c.Run.Before.Get()); q != "" {
		return q
	}
	return c.Run.Question.Get()
}

// anyQuestion is the last question in text, a sentence ending with "?";
// "" if there is none.
func anyQuestion(text string) string {
	i := strings.LastIndex(text, "?")
	if i < 0 {
		return ""
	}
	return question(text[:i+1])
}

// question is the question text ends with, its last sentence; "" if it
// ends otherwise.
func question(text string) string {
	text = strings.TrimSpace(text)
	text = strings.TrimRight(text, " *_)\"'\n")
	if !strings.HasSuffix(text, "?") {
		return ""
	}
	start := strings.LastIndexAny(strings.TrimSuffix(text, "?"), ".!?:\n") + 1
	q := strings.TrimSpace(text[start:])
	if len(q) > 200 {
		q = "…" + q[len(q)-200:]
	}
	return q
}
