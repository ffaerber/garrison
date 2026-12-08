package evals

import (
	"fmt"
	"slices"
	"strings"
)

// Run is one run of a case: what the agent did and answered.
type Run struct {
	Calls  []Call   `json:"calls"`
	Answer string   `json:"answer"`
	Next   []string `json:"next,omitempty"`
	Steps  string   `json:"steps,omitempty"`
	Err    string   `json:"error,omitempty"` // the turn failed
	Seed   int64    `json:"seed"`            // its LLM's: -seed SEED -runs 1 runs it again
	// Misses say what did not hold; none: it passed.
	Misses []string `json:"misses,omitempty"`
}

// Check says what of e did not hold in r.
func (e Expect) Check(r Run) []string {
	var out []string
	tools := make([]string, len(r.Calls))
	for i, c := range r.Calls {
		tools[i] = c.Tool
	}
	// In order, others between.
	at := 0
	for _, want := range e.Calls {
		i := slices.Index(tools[at:], want)
		if i < 0 {
			out = append(out, fmt.Sprintf("calls: no %s (after the ones before it); called: %s", want, list(tools)))
			break
		}
		at += i + 1
	}
	for _, never := range e.Not {
		if slices.Contains(tools, never) {
			out = append(out, "calls "+never)
		}
	}
	for key, t := range e.Args {
		tool, arg, _ := strings.Cut(key, ".")
		var whys []string
		found := false
		for _, c := range r.Calls {
			if c.Tool != tool {
				continue
			}
			why := t.check(flat(c.Args)[arg])
			if why == "" {
				found = true
				break
			}
			whys = append(whys, why)
		}
		switch {
		case found:
		case len(whys) == 0:
			out = append(out, fmt.Sprintf("args %s: no call of %s", key, tool))
		default:
			out = append(out, fmt.Sprintf("args %s: %s", key, strings.Join(whys, "; ")))
		}
	}
	if e.Answer.set() {
		if why := e.Answer.check(r.Answer); why != "" {
			out = append(out, "answer "+why)
		}
	}
	if e.Next.set() {
		if why := e.Next.check(strings.Join(r.Next, "\n")); why != "" {
			out = append(out, "next "+why)
		}
	}
	return out
}

// Unanswered are the tools it called that the case has no answer for, each
// once: a note, not a miss, as the run may have gone where the case did
// not foresee.
func (r Run) Unanswered() []string {
	var out []string
	for _, c := range r.Calls {
		if c.Unanswered && !slices.Contains(out, c.Tool) {
			out = append(out, c.Tool)
		}
	}
	return out
}

func list(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}
