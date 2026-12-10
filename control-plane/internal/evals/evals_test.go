package evals

import (
	"context"
	"encoding/json"
	"fmt"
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

// TestRecord: a recorded turn becomes a case that parses back, with the
// tools' real answers, one per call's keys, the chat before it, what the
// agent was told, and the calls that changed something as expected.
func TestRecord(t *testing.T) {
	lines := `{"id":1,"agent":"garrison/commander","person":"alice","chat":"app:2","status":"done","task":"Can bob and carol help out in todo?","parent":0,"steps":[{"kind":"context","text":"# todo\n\nPeople: alice (admins)."},{"kind":"says","text":"Members or admins?"}]}
{"id":2,"agent":"garrison/commander","person":"alice","chat":"app:2","status":"done","task":"bob as a member, carol as an admin.","parent":0,"steps":[{"kind":"tool","tool":"read_file","text":"{\"unit\":\"todo\",\"repo\":\"config\",\"path\":\"members.yaml\"}"},{"kind":"result","tool":"read_file","text":"admins: [alice]"},{"kind":"tool","tool":"read_file","text":"{\"unit\":\"todo\",\"repo\":\"config\",\"path\":\"README.md\"}"},{"kind":"result","tool":"read_file","text":"# config"},{"kind":"tool","tool":"ask_agent","text":"{\"agent\":\"garrison/operator\",\"task\":\"add them\"}"},{"kind":"result","tool":"ask_agent","text":"Proposed: https://garrison.test/c/todo/config/9"},{"kind":"says","text":"Proposed it: https://garrison.test/c/todo/config/9"}]}
{"id":3,"agent":"garrison/operator","person":"alice","chat":"app:2","status":"done","task":"add them","parent":2,"steps":[]}
`
	turns, err := ReadTurns(strings.NewReader(lines))
	if err != nil || len(turns) != 3 {
		t.Fatalf("%d turns, %v", len(turns), err)
	}
	out, err := Record(turns, 2)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := Parse(out, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := cases[0]
	if c.Agent != "commander" || c.Person != "alice" || c.Say != "bob as a member, carol as an admin." || !strings.Contains(c.UnitMD, "People: alice") {
		t.Errorf("case %+v", c)
	}
	if len(c.History) != 1 || c.History[0].Person != "Can bob and carol help out in todo?" || c.History[0].Agent != "Members or admins?" {
		t.Errorf("history %+v", c.History)
	}
	if len(c.Expect.Calls) != 1 || c.Expect.Calls[0] != "ask_agent" || c.Expect.Answer.Min == 0 {
		t.Errorf("expect %+v", c.Expect)
	}
	f := &fake{}
	f.start(c)
	ask := func(tool, args string) string {
		text, _ := f.Call(context.Background(), "garrison/commander", tool, json.RawMessage(args))
		return text
	}
	if got := ask("read_file", `{"unit":"todo","repo":"config","path":"members.yaml"}`); got != "admins: [alice]" {
		t.Errorf("members.yaml: %q", got)
	}
	if got := ask("read_file", `{"unit":"todo","repo":"config","path":"README.md"}`); got != "# config" {
		t.Errorf("README.md: %q", got)
	}
	if got := ask("ask_agent", `{"agent":"garrison/operator","task":"other words"}`); !strings.Contains(got, "config/9") {
		t.Errorf("ask_agent: %q", got)
	}
	if got := ask("read_file", `{"unit":"todo","repo":"app","path":"main.go"}`); !strings.Contains(got, "not available") {
		t.Errorf("an unrecorded call: %q", got)
	}
	if u := (Run{Calls: f.recorded()}).Unanswered(); len(u) != 1 || u[0] != "read_file" {
		t.Errorf("unanswered %v", u)
	}
}

// TestRecordedAnswersInOrder: the same call answered otherwise later is
// answered so again, in order; a loop is one expected call.
func TestRecordedAnswersInOrder(t *testing.T) {
	step := func(kind, tool, text string) string {
		b, _ := json.Marshal(map[string]any{"kind": kind, "tool": tool, "text": text})
		return string(b)
	}
	call := `{"unit":"todo","repo":"app"}`
	steps := []string{step("context", "", "The unit you work in, todo.")}
	for i, answer := range []string{"Made the repo todo/app, empty.", "error: exists already", "error: exists already"} {
		_ = i
		steps = append(steps, step("tool", "create_repo", call), step("result", "create_repo", answer))
	}
	line := `{"id":3,"agent":"todo/operator","person":"alice","chat":"app:2","parent":2,"task":"The unit you work in, todo.\n\nMake the repo app.","steps":[` + strings.Join(steps, ",") + `]}`
	turns, err := ReadTurns(strings.NewReader(line))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Record(turns, 3)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := Parse(out, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := cases[0]
	if c.Say != "Make the repo app." || c.Agent != "todo/operator" || len(c.Expect.Calls) != 1 {
		t.Errorf("say %q, agent %q, calls %v", c.Say, c.Agent, c.Expect.Calls)
	}
	f := &fake{}
	f.start(c)
	var got []string
	for i := 0; i < 3; i++ {
		text, _ := f.Call(context.Background(), "todo/operator", "create_repo", json.RawMessage(call))
		got = append(got, text)
	}
	if got[0] != "Made the repo todo/app, empty." || got[1] != "error: exists already" || got[2] != "error: exists already" {
		t.Errorf("answers %q", got)
	}
}

func TestCheckAnswers(t *testing.T) {
	turns, err := ReadTurns(strings.NewReader(`{"id":1,"agent":"garrison/operator","steps":[` +
		`{"kind":"tool","tool":"read_file","text":"{\"repo\":\"app\",\"path\":\"README.md\"}"},` +
		`{"kind":"result","tool":"read_file","text":"# app\n\nA small todo app on Postgres. Propose stacks/todo.yaml in todo/config."},` +
		`{"kind":"tool","tool":"read_file","text":"{\"repo\":\"app\",\"path\":\"x.go\"}"},` +
		`{"kind":"result","tool":"read_file","text":"error: gitea GET /repos/todo/app/raw/x.go: 404 not found","error":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	c := Case{Name: "c", Agent: "operator", Tools: map[string]Answers{
		"read_file": {
			{When: map[string]string{"path": "README"}, Text: "# app\n\nA small todo app on Postgres, of the unit todo. Propose stacks/todo.yaml."},
			{When: map[string]string{"path": "members"}, Text: "# app\n\nA small todo app."}, // no call matches: any of the tool's
			{Text: "error: no such file", Error: true},
		},
		"list_files": {{Text: "README.md"}},
	}}
	got := map[string]string{}
	for _, d := range CheckAnswers([]Case{c}, turns) {
		got[fmt.Sprintf("%s#%d", d.Tool, d.Index)] = d.State
		if d.Tool == "read_file" && d.Index == 1 && !d.Any {
			t.Errorf("answer 2 matched no call, but Any is false")
		}
	}
	want := map[string]string{"read_file#0": DriftOK, "read_file#1": DriftOK, "read_file#2": DriftDiffers, "list_files#0": DriftUnseen}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAddCase(t *testing.T) {
	rec := []byte("# Recorded\n- name: greets\n  agent: commander\n  say: hi\n  expect:\n    answer: {min: 20}\n")
	// An agent's file: a list, its comments kept; a name taken gets a number.
	got, err := AddCase("# the commander's cases\n- name: greets\n  say: hello\n", rec, false)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := Parse([]byte(got), "commander")
	if err != nil || len(cases) != 2 || cases[1].Name != "greets (2)" || cases[1].Say != "hi" || !strings.HasPrefix(got, "# the commander's cases") {
		t.Errorf("agent's file: %v %+v\n%s", err, cases, got)
	}
	// A unit's: under cases:, its settings kept; none yet, or none at all.
	for _, file := range []string{"runs: 2\n", ""} {
		got, err := AddCase(file, rec, true)
		if err != nil {
			t.Fatal(err)
		}
		cases, err := ParseUnit([]byte(got), "todo")
		if err != nil || len(cases) != 1 || cases[0].Unit != "todo" || (file != "" && !strings.Contains(got, "runs: 2")) {
			t.Errorf("unit's file %q: %v %+v\n%s", file, err, cases, got)
		}
	}
	if _, err := AddCase("- a\n", rec, true); err == nil {
		t.Error("a unit's file as a list: no error")
	}
}

func TestBest(t *testing.T) {
	res := func(passed, of int) Result {
		r := Result{Passed: passed}
		r.Runs = make([]Run, of)
		return r
	}
	row := func(name string, targeted bool, rs ...Result) Row {
		return Row{Case: Case{Name: name, Agent: "commander"}, Targeted: targeted, Results: rs}
	}
	rows := []Row{
		row("asks which app", true, res(7, 10), res(10, 10), res(10, 10), res(8, 10)),
		row("asks member or admin", false, res(9, 10), res(8, 10), res(5, 10), res(9, 10)),
		row("hands over names", false, res(10, 10), res(10, 10), res(10, 10), res(10, 10)),
	}
	// Variant 1 wins: +3 targeted, one run less elsewhere is chance;
	// variant 2 lowers another case; variant 3 gains only by chance.
	best, why := Best(rows)
	if best != 1 || !strings.Contains(why, "variant 1") {
		t.Errorf("best %d: %s", best, why)
	}
	rows[0].Results = rows[0].Results[:1]
	rows[0].Results = append(rows[0].Results, res(8, 10))
	for i := 1; i < len(rows); i++ {
		rows[i].Results = rows[i].Results[:2]
	}
	if best, why := Best(rows); best != 0 || !strings.Contains(why, "raises no targeted case") {
		t.Errorf("by chance only: %d %s", best, why)
	}
	table := Table(rows, []string{"main", "v1"})
	if !strings.Contains(table, "commander: asks which app") || !strings.Contains(table, "7/10") || !strings.Contains(table, "targeted") {
		t.Errorf("table:\n%s", table)
	}
}
