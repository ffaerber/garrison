// Package evals checks what the agents decide (docs/ideas.md, "Evals"): a
// case says what a person says to an agent, what its tools answer, and
// what must hold of the turn: the tools it calls, with which arguments, and
// its answer. A case runs the agent's real sandbox, prompt and harness on
// the real LLM, with a fake answering every tool, several times; its
// result is a rate, as an LLM decides differently from one run to the
// next. Nothing real is read or changed, so cases run in seconds, on a
// developer's machine (garrison eval, make evals).
package evals

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// File is where an agent's cases are, in its folder of garrison/config.
const File = "evals.yaml"

// Case is one eval.
type Case struct {
	Name string `yaml:"name"`
	// Agent is the agent spoken to: its name (commander, operator) for
	// garrison's, unit/name (todo/coder) for one working in a unit; by
	// default the agent whose folder holds the case, in garrison.
	Agent string `yaml:"agent,omitempty"`
	// Unit is the unit whose config holds the case (UnitFile), "" for an
	// agent's own: an agent named alone is then the one working there.
	Unit   string `yaml:"-"`
	Person string `yaml:"person,omitempty"` // who speaks; alice by default
	Admin  bool   `yaml:"admin,omitempty"`  // a root admin
	// UnitMD is what the agent is told of the unit, or of the person's
	// units for garrison's agents, as unit.md; also read_unit's answer.
	UnitMD string `yaml:"unit_md,omitempty"`
	// History is the chat before: what the person and the agent said.
	History []Message `yaml:"history,omitempty"`
	Say     string    `yaml:"say"`
	// Tools are the tools' answers, by name. A tool without one answers
	// that it is not available here, except suggest, load_skill,
	// read_skill_file and the blueprints', which answer as in production.
	Tools  map[string]Answers `yaml:"tools,omitempty"`
	Expect Expect             `yaml:"expect,omitempty"`
	Runs   int                `yaml:"runs,omitempty"` // 0: the runner's
	// Min is the share of runs it must pass, if not the runner's: a
	// weakness known and measured, kept from getting worse until it is
	// fixed (say why beside it).
	Min float64 `yaml:"min,omitempty"`
}

// Message is one message of the chat before.
type Message struct {
	Person string `yaml:"person,omitempty"`
	Agent  string `yaml:"agent,omitempty"`
}

// Answers are a tool's answers: the first whose When matches the call's
// arguments.
type Answers []Answer

// Answer is what a tool answers.
type Answer struct {
	// When names arguments and patterns they must match; empty: any call.
	When  map[string]string `yaml:"when,omitempty"`
	Text  string            `yaml:"answer,omitempty"`
	Error bool              `yaml:"error,omitempty"`
}

// UnmarshalYAML takes a plain string as one answer to every call.
func (a *Answers) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*a = Answers{{Text: n.Value}}
		return nil
	}
	var list []Answer
	if err := n.Decode(&list); err != nil {
		return err
	}
	*a = list
	return nil
}

// Expect is what must hold of a turn.
type Expect struct {
	// Calls are tools it calls, in this order; others may come between.
	Calls []string `yaml:"calls,omitempty"`
	// Not are tools it never calls.
	Not []string `yaml:"not,omitempty"`
	// Args are "tool.argument": a call of the tool whose argument matches.
	Args map[string]Text `yaml:"args,omitempty"`
	// Answer is what the person reads.
	Answer Text `yaml:"answer,omitempty"`
	// Next are the next steps it offers (suggest), one per line.
	Next Text `yaml:"next,omitempty"`
}

// Text is what a text must be: Matches and not Not (regular expressions,
// case-insensitive), at least Min bytes long.
type Text struct {
	Matches string `yaml:"matches,omitempty"`
	Not     string `yaml:"not,omitempty"`
	Min     int    `yaml:"min,omitempty"`
}

// UnmarshalYAML takes a plain string as Matches.
func (t *Text) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		t.Matches = n.Value
		return nil
	}
	type plain Text
	return n.Decode((*plain)(t))
}

// set tells whether anything is asked of the text.
func (t Text) set() bool { return t.Matches != "" || t.Not != "" || t.Min > 0 }

// check says what is wrong with s, or "".
func (t Text) check(s string) string {
	switch {
	case t.Min > 0 && len(strings.TrimSpace(s)) < t.Min:
		return fmt.Sprintf("shorter than %d", t.Min)
	case t.Matches != "" && !regexp.MustCompile("(?is)"+t.Matches).MatchString(s):
		return fmt.Sprintf("does not match %q", t.Matches)
	case t.Not != "" && regexp.MustCompile("(?is)"+t.Not).MatchString(s):
		return fmt.Sprintf("matches %q", t.Not)
	}
	return ""
}

// UnitFile is where a unit's cases are, in its config repo, under cases:
// beside the check's settings (runs, max_turns, block_on_drop).
const UnitFile = "evals.yaml"

// ParseUnit reads a unit's UnitFile: its cases, each naming its agent.
func ParseUnit(data []byte, unit string) ([]Case, error) {
	var f struct {
		Cases yaml.Node `yaml:"cases"`
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	if f.Cases.Kind == 0 {
		return nil, nil
	}
	raw, err := yaml.Marshal(&f.Cases)
	if err != nil {
		return nil, err
	}
	cases, err := Parse(raw, "")
	if err != nil {
		return nil, err
	}
	for i := range cases {
		if cases[i].Agent == "" {
			return nil, fmt.Errorf("case %q: agent is required", cases[i].Name)
		}
		cases[i].Unit = unit
	}
	return cases, nil
}

// Parse reads a file of cases; agent is the folder's agent, the default.
func Parse(data []byte, agent string) ([]Case, error) {
	var cases []Case
	if err := yaml.Unmarshal(data, &cases); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i := range cases {
		c := &cases[i]
		if c.Name == "" || c.Say == "" {
			return nil, fmt.Errorf("case %d: name and say are required", i+1)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("case %q: twice", c.Name)
		}
		seen[c.Name] = true
		if c.Agent == "" {
			c.Agent = agent
		}
		if c.Person == "" {
			c.Person = "alice"
		}
		for _, p := range c.patterns() {
			if _, err := regexp.Compile("(?is)" + p); err != nil {
				return nil, fmt.Errorf("case %q: %v", c.Name, err)
			}
		}
		for k := range c.Expect.Args {
			if tool, arg, ok := strings.Cut(k, "."); !ok || tool == "" || arg == "" {
				return nil, fmt.Errorf("case %q: args: %q is not tool.argument", c.Name, k)
			}
		}
	}
	return cases, nil
}

// patterns are every regular expression of the case.
func (c Case) patterns() []string {
	var out []string
	text := func(t Text) { out = append(out, t.Matches, t.Not) }
	text(c.Expect.Answer)
	text(c.Expect.Next)
	for _, t := range c.Expect.Args {
		text(t)
	}
	for _, as := range c.Tools {
		for _, a := range as {
			for _, p := range a.When {
				out = append(out, p)
			}
		}
	}
	return out
}
