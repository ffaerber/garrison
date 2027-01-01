package agentapi

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"garrison/control-plane/internal/sandbox"
)

// harness makes a turn of Pi's events: what the person reads (the answer,
// as it streams, and the steps before it), the links of the changes the
// tools opened, the next steps offered, and whether the turn must stop
// (its tool calls used up, or the same failing call again and again). The
// same code runs a live turn (sandboxTurn) and a recorded one (Replay).
type harness struct {
	out   output
	run   sandbox.Run  // Before, Question and Repeats
	max   int          // tool calls of a turn
	stop  func()       // ends the turn early
	tell  func(string) // says something to the agent during the turn; nil in a replay
	where string       // agent and chat, for the log

	calls, running int
	capped, looped bool
	// offering: the message whose tools run now gave the answer and calls
	// suggest alone; offered: its next steps are out, and the turn is over.
	offering, offered bool
	failure           string // the LLM's error that ended it
	// Text goes out as Pi writes it. Whether a message is the answer or a
	// step before a tool call shows only at its end, so a step's text
	// stays in the answer, and the next message's follows a blank line.
	streamed, wrote bool
	said            strings.Builder
	cards           []string // "Review it: …" lines of the changes the tools opened
	steps           []string // next steps the agent offered (suggest)
}

func (h *harness) say(s string) {
	if !h.streamed && h.wrote {
		h.out.content("\n\n")
	}
	h.out.content(s)
	h.said.WriteString(s)
	h.streamed, h.wrote = true, true
}

// offers tells whether a turn's next steps end it: a person reads its
// answer. An agent another one asked, or a routine's, goes on.
func (h *harness) offers() bool { return !h.run.Unattended && len(h.run.Chain) <= 1 }

// on takes one of Pi's events.
func (h *harness) on(ev sandbox.Event) {
	if h.offered {
		return // what Pi still sent before it stopped
	}
	switch ev.Type {
	case "message_update":
		if ev.Delta == nil {
			return
		}
		switch ev.Delta.Type {
		case "thinking_delta":
			h.out.reasoning(ev.Delta.Delta)
		case "text_delta":
			h.say(ev.Delta.Delta)
		}
	case "message_end":
		m := ev.Message
		if m == nil || m.Role != "assistant" {
			return
		}
		was := h.streamed
		h.streamed = false
		h.offering = was && m.StopReason == "toolUse" && onlySuggest(m.Tools())
		switch m.StopReason {
		case "toolUse":
			h.run.Before.Set(m.Text())
			// A question ending the message, or anywhere in one that
			// offers the person next steps (suggest): it is theirs to
			// answer, in this turn's answer.
			q := question(m.Text())
			if q == "" && onlySuggest(m.Tools()) {
				q = anyQuestion(m.Text())
			}
			if q != "" && h.run.Question.Get() == "" {
				h.run.Question.Set(q)
			}
			// Text before suggest alone is the answer the steps follow: it
			// stays, and what comes after is added.
			if was && onlySuggest(m.Tools()) {
				break
			}
			if was {
				if st, ok := h.out.(stepper); ok {
					st.step()
				}
			} else if t := strings.TrimSpace(m.Text()); t != "" {
				h.out.reasoning(t + "\n")
			}
		case "error":
			h.failure = m.ErrorMessage
		case "aborted":
		default:
			if !was { // a provider that does not stream
				h.say(m.Text())
				h.streamed = false
			}
		}
	case "tool_execution_start":
		h.calls++
		h.running++
		// An agent does not know its limit: some looked for what cannot be
		// found until it was reached, and the person had no answer at all.
		if h.tell != nil && h.calls == h.max-h.max/4 {
			h.tell(nearlyUsedUp(h.calls, h.max))
		}
		h.out.reasoning(fmt.Sprintf("%s(%s)\n", ev.ToolName, shorten(string(ev.Args), 200)))
	case "tool_execution_end":
		// Used up: stopped once its last call is done, not in the middle of
		// it, which cut off a merge.
		if h.running--; h.calls >= h.max && h.running <= 0 && !h.capped {
			h.capped = true
			h.stop()
		}
		if h.run.Repeats.Stuck() && !h.looped {
			h.looped = true
			h.stop()
		}
		if !ev.IsError && ev.Result != nil {
			for _, c := range ev.Result.Content {
				h.cards = append(h.cards, reviewLine.FindAllString(c.Text, -1)...)
				if strings.HasSuffix(ev.ToolName, "suggest") {
					for _, m := range nextStep.FindAllStringSubmatch(c.Text, -1) {
						h.steps = append(h.steps, m[1])
					}
				}
			}
		}
		// The person has the answer and the next steps, and is to choose:
		// the turn ends here, whatever the model would do next. Told to end
		// it itself, the operator took a step of its own, "Call it shop",
		// for the person's reply, and made the unit.
		if h.offering && !ev.IsError && h.running <= 0 && len(h.steps) > 0 && h.offers() {
			h.offered = true
			h.stop()
		}
		if ev.IsError && ev.Result != nil {
			var b strings.Builder
			for _, c := range ev.Result.Content {
				b.WriteString(c.Text)
			}
			h.out.reasoning("  → " + shorten(b.String(), 300) + "\n")
		}
	case "auto_retry_start":
		h.out.reasoning("The LLM failed (" + shorten(ev.ErrorMessage, 200) + "); retrying.\n")
	case "extension_error":
		log.Printf("agents: %s: extension error: %s", h.where, ev.Error)
	}
}

// nearlyUsedUp is what an agent hears when most of its turn's tool calls
// are used.
func nearlyUsedUp(calls, max int) string {
	return fmt.Sprintf("This is from Garrison, not from the person: this turn has used %d of its %d tool calls, and after %d it ends without an answer. Stop looking for what you have not found by now. Finish what matters most of what was asked with the calls left, then answer: what you did, what is left, and what you could not check.", calls, max, max)
}

// end is how the turn ended: err, Pi's, unless the harness stopped it, or
// the LLM failed; ctxErr is the turn's context's, which stopped it first.
func (h *harness) end(err, ctxErr error) error {
	switch {
	case h.offered && ctxErr == nil:
		return nil
	case h.looped && ctxErr == nil:
		return fmt.Errorf("it called the same tool the same failing way %d times in a row; ask it again, saying what to change", sandbox.StopAfter)
	case h.capped && ctxErr == nil:
		return fmt.Errorf("it used all %d tool calls of a turn; ask it to go on", h.max)
	case err == nil && h.failure != "":
		return errors.New(h.failure)
	}
	return err
}

// addCards adds to the answer the link of each change the person is to
// approve or merge that the model left out.
func (h *harness) addCards() {
	for _, line := range missingCards(h.said.String(), h.cards) {
		h.streamed = false
		h.say(line)
	}
}

// Replayed is what the harness made of a recorded turn, as the app shows
// it: the answer, the steps before it, the next steps offered, and the
// question it left the person, if any.
type Replayed struct {
	SaidInApp
	Question string
	Err      string
}

// Replay feeds a turn's recorded events (events.EventKeeper) through the
// harness again, with no sandbox and no LLM: what it makes of them now.
func Replay(evs []sandbox.Event) Replayed {
	turn := &appTurn{}
	out := &appOut{turn: turn}
	run := sandbox.Run{Before: &sandbox.Text{}, Question: &sandbox.Text{}, Repeats: &sandbox.Repeats{}}
	h := &harness{out: out, run: run, max: 1 << 30, stop: func() {}, where: "replay"}
	for _, ev := range evs {
		h.on(ev)
	}
	var r Replayed
	if err := h.end(nil, nil); err != nil {
		r.Err = err.Error()
	} else {
		h.addCards()
	}
	r.Answer, r.Next, r.Question = out.answer(), h.steps, run.Question.Get()
	turn.mu.Lock()
	r.Steps = turn.steps.String()
	turn.mu.Unlock()
	return r
}
