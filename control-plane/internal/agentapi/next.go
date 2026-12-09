package agentapi

import (
	"regexp"
	"sync"
	"time"
)

// An agent offers next steps with the gateway's tool suggest, which answers
// "Next step: …" lines. They are kept per chat until its next turn, and go
// with the end of the turn to the app (done's next), which shows them as
// buttons under the answer; a click sends the step as the next message.

var nextStep = regexp.MustCompile(`(?m)^Next step: (.+)$`)

type nextSteps struct {
	mu    sync.Mutex
	steps map[string]offered
}

type offered struct {
	steps []string
	at    time.Time
}

// set keeps steps for chat; none drops what it had.
func (n *nextSteps) set(chat string, steps []string) {
	if chat == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.steps == nil {
		n.steps = map[string]offered{}
	}
	if len(steps) == 0 {
		delete(n.steps, chat)
		return
	}
	if len(n.steps) > 10000 { // chats long gone
		for c, o := range n.steps {
			if time.Since(o.at) > time.Hour {
				delete(n.steps, c)
			}
		}
	}
	n.steps[chat] = offered{steps, time.Now()}
}

func (n *nextSteps) get(chat string) []string {
	if chat == "" {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.steps[chat].steps
}
