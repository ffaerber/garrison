package evals

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/agents"
)

// Turn is one agent's turn as agent_traces holds it, a row as JSON
// (test/vm/steps.sh exports them to bin/traces/STEP.jsonl).
type Turn struct {
	ID     int64  `json:"id"`
	Unit   string `json:"unit"`
	Agent  string `json:"agent"`
	Person string `json:"person"`
	Chat   string `json:"chat"`
	Status string `json:"status"`
	Task   string `json:"task"`
	Parent int64  `json:"parent"`
	Steps  []struct {
		Kind  string `json:"kind"`
		Tool  string `json:"tool"`
		Text  string `json:"text"`
		Error bool   `json:"error"`
	} `json:"steps"`
}

// ReadTurns reads turns, one JSON object per line.
func ReadTurns(r io.Reader) ([]Turn, error) {
	var out []Turn
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var t Turn
		if err := json.Unmarshal(line, &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, sc.Err()
}

// answer is the last thing the turn said: what the person read.
func (t Turn) answer() string {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		if t.Steps[i].Kind == "says" {
			return t.Steps[i].Text
		}
	}
	return ""
}

// told is what the turn was told of its units, if it was.
func (t Turn) told() string {
	for _, s := range t.Steps {
		if s.Kind == "context" {
			return s.Text
		}
	}
	return ""
}

// Changing are the tools that change something or hand work over: a
// recorded case expects these calls again, in order.
func Changing(tool string) bool {
	for _, p := range []string{"propose_", "create_", "generate_"} {
		if strings.HasPrefix(tool, p) {
			return true
		}
	}
	return slices.Contains([]string{"merge_change", "take_snapshot", "add_routine", "ask_agent", "ask_person", "add_provider"}, tool)
}

// keys are the arguments that tell one call of a tool from another (which
// unit, repo, file, service): a recorded answer is for calls with the same
// ones. Free text (a task, a file's content) varies from run to run.
var keys = []string{"unit", "in_unit", "repo", "path", "stack", "service", "agent", "name", "skill", "branch", "base", "template", "url", "query"}

// Record makes a case of turn id: what the person said, what the agent was
// told and the chat before (earlier turns of the chat), each tool's real
// answers, and as its expectations the calls that changed something or
// handed work over, and that the answer is not empty. The rest of what
// must hold is the author's to write.
func Record(turns []Turn, id int64) ([]byte, error) {
	i := slices.IndexFunc(turns, func(t Turn) bool { return t.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("no turn %d", id)
	}
	t := turns[i]
	say := t.Task
	// A turn handed over starts with what it was told: that is unit_md.
	if told := t.told(); told != "" {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(say), told); ok {
			say = strings.TrimSpace(rest)
		}
	}
	c := Case{Name: name(say), Agent: t.Agent, Person: t.Person, Say: say, UnitMD: t.told(), Tools: map[string]Answers{}}
	if unit, n, ok := strings.Cut(t.Agent, "/"); ok && unit == agents.PlatformUnit {
		c.Agent = n
	}
	for _, e := range turns[:i] {
		if e.Chat != t.Chat || e.Agent != t.Agent || e.Person != t.Person || e.Parent != 0 || t.Chat == "" {
			continue
		}
		c.History = append(c.History, Message{Person: e.Task, Agent: e.answer()})
		if c.UnitMD == "" {
			c.UnitMD = e.told()
		}
	}
	type call struct{ tool, args string }
	var pending []call
	for _, s := range t.Steps {
		switch s.Kind {
		case "tool":
			pending = append(pending, call{s.Tool, s.Text})
			// The same call again and again (a loop) is one expectation.
			if n := len(c.Expect.Calls); Changing(s.Tool) && (n == 0 || c.Expect.Calls[n-1] != s.Tool) {
				c.Expect.Calls = append(c.Expect.Calls, s.Tool)
			}
		case "result":
			j := slices.IndexFunc(pending, func(p call) bool { return p.tool == s.Tool })
			if j < 0 {
				continue
			}
			p := pending[j]
			pending = slices.Delete(pending, j, j+1)
			add(c.Tools, p.tool, p.args, s.Text, s.Error)
		}
	}
	c.Expect.Answer = Text{Min: 20}
	out, err := yaml.Marshal([]Case{c})
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("# Recorded from turn %d of %s (%s): the tools' answers are the real ones.\n# Write what must hold of the turn under expect before adding it to %s.\n", t.ID, t.Agent, t.Status, File)
	return append([]byte(head), out...), nil
}

// add records a call's answer, by the keys it was called with. The same
// call answered otherwise later (made, then "exists already") adds that
// answer after it: the fake gives them in order, the last one again.
func add(tools map[string]Answers, tool, args, text string, isErr bool) {
	when := map[string]string{}
	for k, v := range flat(json.RawMessage(args)) {
		if slices.Contains(keys, k) && v != "" && len(v) <= 200 {
			when[k] = "^" + regexp.QuoteMeta(v) + "$"
		}
	}
	list := tools[tool]
	for i := len(list) - 1; i >= 0; i-- {
		if fmt.Sprint(list[i].When) == fmt.Sprint(when) {
			if list[i].Text == text && list[i].Error == isErr {
				return // as the one before
			}
			break
		}
	}
	tools[tool] = append(list, Answer{When: when, Text: text, Error: isErr})
}

// name is a case's name from what the person said.
func name(task string) string {
	s := strings.Join(strings.Fields(strings.ToLower(task)), " ")
	if len(s) > 60 {
		s = s[:60]
		if i := strings.LastIndex(s, " "); i > 20 {
			s = s[:i]
		}
	}
	return strings.TrimRight(s, ".,!?")
}

// MarshalYAML writes one answer to every call as a plain string.
func (a Answers) MarshalYAML() (any, error) {
	if len(a) == 1 && len(a[0].When) == 0 && !a[0].Error {
		return a[0].Text, nil
	}
	return []Answer(a), nil
}

// MarshalYAML writes a Text of only Matches as a plain string.
func (t Text) MarshalYAML() (any, error) {
	if t.Not == "" && t.Min == 0 {
		return t.Matches, nil
	}
	type plain Text
	return plain(t), nil
}
