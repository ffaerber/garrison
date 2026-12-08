package evals

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
)

// TestTheWrittenCasesParse: every evals.yaml of the default agents reads,
// and names an agent that exists.
func TestTheWrittenCasesParse(t *testing.T) {
	files := agents.PlatformFiles()
	cases, err := Cases(files, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	set := &agentSet{files: files, units: map[string][]agents.Agent{}}
	for _, c := range cases {
		if _, ok, err := set.Get(context.Background(), AgentID(c.Agent)); err != nil || !ok {
			t.Errorf("%s: no agent %s (%v)", c.Name, c.Agent, err)
		}
	}
}

func TestCheck(t *testing.T) {
	cases, err := Parse([]byte(`
- name: members
  say: bob as a member
  expect:
    calls: [read_file, propose_change]
    not: [ask_person]
    args:
      propose_change.content: 'members:.*bob'
    answer: { matches: 'c/todo/config/9', min: 10 }
    next: coder
`), "operator")
	if err != nil {
		t.Fatal(err)
	}
	e := cases[0].Expect
	call := func(tool, args string) Call { return Call{Tool: tool, Args: json.RawMessage(args)} }
	good := Run{
		Calls:  []Call{call("read_file", `{"path":"members.yaml"}`), call("list_members", `{}`), call("propose_change", `{"content":"admins: [alice]\nmembers: [bob]"}`)},
		Answer: "Proposed: https://garrison.test/c/todo/config/9",
		Next:   []string{"Have the coder look"},
	}
	if m := e.Check(good); len(m) != 0 {
		t.Errorf("a good run misses %v", m)
	}
	bad := Run{
		Calls:  []Call{call("propose_change", `{"content":"members: []"}`), call("read_file", `{}`), call("ask_person", `{}`)},
		Answer: "Which?",
	}
	got := strings.Join(e.Check(bad), "\n")
	for _, want := range []string{"calls: no propose_change", "calls ask_person", "args propose_change.content: does not match", "answer shorter than 10", "next does not match"} {
		if !strings.Contains(got, want) {
			t.Errorf("misses %q, want %q", got, want)
		}
	}
	if cases[0].Agent != "operator" || cases[0].Person != "alice" {
		t.Errorf("defaults: %+v", cases[0])
	}
	if _, err := Parse([]byte("- name: x\n  say: y\n  expect:\n    answer: '('\n"), "a"); err == nil {
		t.Error("a bad pattern parses")
	}
}

// TestFakeAnswers: the case's answer whose when matches; suggest and the
// skills as in production; anything else not available.
func TestFakeAnswers(t *testing.T) {
	cases, err := Parse([]byte(`
- name: x
  say: y
  tools:
    read_file:
      - when: { path: 'members\.yaml' }
        answer: "admins: [alice]"
      - answer: "other"
    list_members: "alice"
`), "operator")
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{files: map[string]string{"agents/operator/skills/units/SKILL.md": "How units work.", "agents/operator/skills/units/example.yaml": "a: 1"},
		agents: func(string) (agents.Agent, bool) {
			return agents.Agent{Skills: []agents.Skill{{Name: "units", Dir: "agents/operator/skills/units"}}}, true
		}}
	f.start(cases[0])
	ask := func(tool, args string) (string, bool) {
		return f.Call(context.Background(), "garrison/operator", tool, json.RawMessage(args))
	}
	if got, _ := ask("read_file", `{"path":"members.yaml"}`); got != "admins: [alice]" {
		t.Errorf("read_file members.yaml: %q", got)
	}
	if got, _ := ask("read_file", `{"path":"README.md"}`); got != "other" {
		t.Errorf("read_file README.md: %q", got)
	}
	if got, _ := ask("suggest", `{"next":["Have the coder fix it"]}`); !strings.Contains(got, "Next step: Have the coder fix it") {
		t.Errorf("suggest: %q", got)
	}
	if got, _ := ask("load_skill", `{"name":"units"}`); !strings.Contains(got, "How units work.") || !strings.Contains(got, "- example.yaml") {
		t.Errorf("load_skill: %q", got)
	}
	if got, isErr := ask("create_unit", `{}`); !isErr || !strings.Contains(got, "not available") {
		t.Errorf("create_unit: %q %v", got, isErr)
	}
	if calls := f.recorded(); len(calls) != 5 || calls[0].Tool != "read_file" {
		t.Errorf("recorded %+v", calls)
	}
}
