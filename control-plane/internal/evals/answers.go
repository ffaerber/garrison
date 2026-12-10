package evals

import (
	"regexp"
	"slices"
	"strings"
)

// A case's tool answers are what the gateway said when they were written
// or recorded. The gateway's wording changes (a tool says more, or refuses
// otherwise), and a case whose answers it no longer gives tests the agent
// against a world that is gone. CheckAnswers compares them with the real
// answers in recorded turns (bin/traces/STEP.jsonl, each full run's):
// each answer of a case against the real ones of its tool, of calls its
// When matches if there are any, and says which have words no real answer
// has.

// Drift is what the recorded turns say of one answer of a case.
type Drift struct {
	Case  Case
	Tool  string
	Index int    // which of the tool's answers
	State string // DriftOK, DriftDiffers or DriftUnseen
	// Calls are the real calls it was compared with; Any tells whether
	// they are every call of the tool, as none matched its When.
	Calls int
	Any   bool
	// Unknown is the share of its words that the closest real answer
	// lacks; Closest is that answer.
	Unknown float64
	Closest string
}

// The states of an answer.
const (
	DriftOK      = "ok"
	DriftDiffers = "differs"
	DriftUnseen  = "unseen" // no recorded turn called the tool so
)

// MaxUnknown is the share of an answer's words the closest real answer may
// lack before it differs: names and numbers of the case's own world are
// allowed, other wording is not.
const MaxUnknown = 0.34

// realCall is a tool call of a recorded turn, with its answer.
type realCall struct {
	tool  string
	args  map[string]string
	text  string
	isErr bool
}

// calls are the recorded turns' tool calls, each with its result.
func calls(turns []Turn) []realCall {
	var out []realCall
	for _, t := range turns {
		var pending []realCall
		for _, s := range t.Steps {
			switch s.Kind {
			case "tool":
				pending = append(pending, realCall{tool: s.Tool, args: flat([]byte(s.Text))})
			case "result":
				j := slices.IndexFunc(pending, func(p realCall) bool { return p.tool == s.Tool })
				if j < 0 {
					continue
				}
				c := pending[j]
				pending = slices.Delete(pending, j, j+1)
				c.text, c.isErr = s.Text, s.Error
				out = append(out, c)
			}
		}
	}
	return out
}

// CheckAnswers compares every tool answer of cases with the real ones of
// turns.
func CheckAnswers(cases []Case, turns []Turn) []Drift {
	real := calls(turns)
	var out []Drift
	for _, c := range cases {
		tools := make([]string, 0, len(c.Tools))
		for t := range c.Tools {
			tools = append(tools, t)
		}
		slices.Sort(tools)
		for _, tool := range tools {
			for i, a := range c.Tools[tool] {
				out = append(out, check(c, tool, i, a, real))
			}
		}
	}
	return out
}

// check compares answer a with the real calls of its tool.
func check(c Case, tool string, i int, a Answer, real []realCall) Drift {
	d := Drift{Case: c, Tool: tool, Index: i, State: DriftUnseen}
	var same, matching []realCall
	for _, r := range real {
		// A real error for an answer that is none (or the other way
		// round) is another kind of answer.
		if r.tool != tool || r.isErr != a.Error {
			continue
		}
		same = append(same, r)
		if len(a.When) > 0 && matches(a.When, r.args) {
			matching = append(matching, r)
		}
	}
	with := matching
	if len(with) == 0 {
		with, d.Any = same, len(a.When) > 0
	}
	if len(with) == 0 {
		return d
	}
	d.Calls = len(with)
	want := words(a.Text)
	d.Unknown = 2 // above any share
	for _, r := range with {
		if u := unknown(want, words(r.text)); u < d.Unknown {
			d.Unknown, d.Closest = u, r.text
		}
	}
	d.State = DriftOK
	if d.Unknown > MaxUnknown {
		d.State = DriftDiffers
	}
	return d
}

// word is what counts as a word of an answer's wording: letters, at
// least four, so names of four or more letters count too, but "a", "the"
// and numbers do not.
var word = regexp.MustCompile(`[A-Za-z]{4,}`)

// words are the distinct words of s, in lower case.
func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range word.FindAllString(s, -1) {
		out[strings.ToLower(w)] = true
	}
	return out
}

// unknown is the share of want that have lacks; 0 for no words.
func unknown(want, have map[string]bool) float64 {
	if len(want) == 0 {
		return 0
	}
	n := 0
	for w := range want {
		if !have[w] {
			n++
		}
	}
	return float64(n) / float64(len(want))
}
