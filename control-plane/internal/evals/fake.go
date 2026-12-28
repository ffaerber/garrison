package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gateway"
)

// sortedKeys are m's keys in order.
func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// Call is one tool call of a turn.
type Call struct {
	Agent  string          `json:"agent"`
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Answer string          `json:"answer"`
	Error  bool            `json:"error,omitempty"`
	// Unanswered: the case has no answer for it, so the agent was told
	// the tool is not available, and may have gone where it would not.
	Unanswered bool `json:"unanswered,omitempty"`
}

// fake answers the tool calls of the case running now and records them
// (agentapi.FakeTools). One case runs at a time.
type fake struct {
	files  map[string]string // garrison/config, for the skills
	agents func(id string) (agents.Agent, bool)

	mu     sync.Mutex
	c      Case
	calls  []Call
	served map[string]int // how often each group of answers was given, this run
}

// start begins a run of c.
func (f *fake) start(c Case) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.c, f.calls, f.served = c, nil, map[string]int{}
}

// recorded are the run's calls.
func (f *fake) recorded() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fake) Call(ctx context.Context, agent, name string, raw json.RawMessage) (string, bool) {
	f.mu.Lock()
	c := f.c
	f.mu.Unlock()
	text, isErr, ok := f.answer(c, agent, name, raw)
	f.mu.Lock()
	f.calls = append(f.calls, Call{Agent: agent, Tool: name, Args: raw, Answer: text, Error: isErr, Unanswered: !ok})
	f.mu.Unlock()
	return text, isErr
}

// answer is what tool name answers; ok is false for a call the case has no
// answer for.
func (f *fake) answer(c Case, agent, name string, raw json.RawMessage) (text string, isErr, ok bool) {
	args := flat(raw)
	// The answers with the When of the first that matches, in order: the
	// first call gets the first, the next the next, and so on, the last
	// one again after that.
	var group Answers
	for _, a := range c.Tools[name] {
		if matches(a.When, args) && (group == nil || fmt.Sprint(a.When) == fmt.Sprint(group[0].When)) {
			group = append(group, a)
		}
	}
	if len(group) > 0 {
		key := name + "\x00" + fmt.Sprint(group[0].When)
		f.mu.Lock()
		n := f.served[key]
		f.served[key] = n + 1
		f.mu.Unlock()
		a := group[min(n, len(group)-1)]
		return a.Text, a.Error, true
	}
	switch name {
	case "suggest":
		var in struct {
			Next []string `json:"next"`
		}
		json.Unmarshal(raw, &in)
		out, err := gateway.Suggest(in.Next)
		if err != nil {
			return "error: " + err.Error(), true, true
		}
		return out, false, true
	case "load_skill", "read_skill_file":
		text, isErr := f.skill(agent, name, args)
		return text, isErr, true
	case "find_blueprints", "read_blueprint":
		if a, found := f.agents(agent); found {
			out, err := gateway.AnswerBlueprint(f.files, &a, name, args["area"], args["name"])
			if err != nil {
				return "error: " + err.Error(), true, true
			}
			return out, false, true
		}
	case "read_unit":
		if c.UnitMD != "" {
			return c.UnitMD, false, true
		}
	}
	return fmt.Sprintf("error: %s is not available here", name), true, false
}

// skill answers load_skill and read_skill_file from garrison/config's
// files, as the gateway does.
func (f *fake) skill(agent, name string, args map[string]string) (string, bool) {
	a, ok := f.agents(agent)
	if !ok {
		return "error: no such agent", true
	}
	want := args["name"]
	if name == "read_skill_file" {
		want = args["skill"]
	}
	i := slices.IndexFunc(a.Skills, func(s agents.Skill) bool { return s.Name == want })
	if i < 0 {
		return fmt.Sprintf("error: no skill %q", want), true
	}
	dir := a.Skills[i].Dir
	if name == "read_skill_file" {
		body, ok := f.files[dir+"/"+args["path"]]
		if !ok {
			return "error: no such file", true
		}
		return body, false
	}
	var files []string
	for p := range f.files {
		if rest, ok := strings.CutPrefix(p, dir+"/"); ok && rest != agents.SkillFile {
			files = append(files, rest)
		}
	}
	sort.Strings(files)
	out := f.files[dir+"/"+agents.SkillFile]
	if len(files) > 0 {
		out += "\n\nFiles of this skill (read them with read_skill_file):\n- " + strings.Join(files, "\n- ")
	}
	return out, false
}

// matches tells whether args match every pattern of when.
func matches(when map[string]string, args map[string]string) bool {
	for k, p := range when {
		if !regexp.MustCompile("(?is)" + p).MatchString(args[k]) {
			return false
		}
	}
	return true
}

// flat are a call's arguments as text: strings as they are, anything else
// as JSON.
func flat(raw json.RawMessage) map[string]string {
	var m map[string]json.RawMessage
	json.Unmarshal(raw, &m)
	out := map[string]string{}
	for k, v := range m {
		var s string
		if json.Unmarshal(v, &s) == nil {
			out[k] = s
		} else {
			out[k] = string(v)
		}
	}
	return out
}
