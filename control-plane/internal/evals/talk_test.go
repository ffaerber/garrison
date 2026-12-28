package evals

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gateway"
)

// The conversations of the default agents read, and name blueprints that
// are there.
func TestTheWrittenTalksParse(t *testing.T) {
	files := agents.PlatformFiles()
	talks, err := Talks(files, "")
	if err != nil || len(talks) == 0 {
		t.Fatalf("%d talks, %v", len(talks), err)
	}
	for _, k := range talks {
		if b := k.Expect.Blueprint; b != "" && b != "none" && files["blueprints/"+b+"/blueprint.yaml"] == "" {
			t.Errorf("%s: there is no blueprint %s", k.Name, b)
		}
	}
}

// said answers each turn with the next of its answers, and calls the
// tools that go with it.
type said struct {
	answers []string
	calls   [][2]string
	heard   []string
}

func (s *said) EvalTurn(ctx context.Context, e agentapi.EvalRun, _ gateway.Person, history []agentapi.Message, say string) (agentapi.SaidInApp, error) {
	n := len(s.heard)
	s.heard = append(s.heard, say)
	if s.calls[n][0] != "" {
		e.Fake.Call(ctx, "garrison/commander", s.calls[n][0], json.RawMessage(s.calls[n][1]))
	}
	return agentapi.SaidInApp{Answer: s.answers[n]}, nil
}

func TestATalk(t *testing.T) {
	talks, err := ParseTalks([]byte(`
- name: films
  wish: I want to watch films.
  is: Someone with a TV.
  tools: { ask_agent: Done. }
  expect:
    blueprint: media
    says: [jellyfin]
    never: ['\bstacks?\b']
    task: 'operator.*media'
`), "commander")
	if err != nil {
		t.Fatal(err)
	}
	hold := func(s *said, person ...string) TalkRun {
		r := For(s, agents.PlatformFiles(), agents.Sampling{})
		return r.Talk(context.Background(), talks[0], 1, func(context.Context, []agentapi.Message) (string, error) {
			next := person[0]
			person = person[1:]
			return next, nil
		})
	}
	good := &said{
		answers: []string{"Who adds films?", "You get Jellyfin. Shall I?", "The operator set it up."},
		calls:   [][2]string{{"read_blueprint", `{"name":"media"}`}, {}, {"ask_agent", `{"agent":"garrison/operator","task":"Build the blueprint media"}`}},
	}
	run := hold(good, "Just me.", "YES.")
	if len(run.Misses) != 0 || !run.Agreed || strings.Join(good.heard, "|") != "I want to watch films.|Just me.|"+Yes {
		t.Errorf("a good talk: %+v, heard %q", run.Misses, good.heard)
	}
	bad := &said{
		answers: []string{"I made a stack. Which? Where? Who? When?"},
		calls:   [][2]string{{"ask_agent", `{"agent":"garrison/operator","task":"media"}`}},
	}
	got := strings.Join(hold(bad, "BYE").Misses, "\n")
	for _, want := range []string{"4 questions", "before the yes", `says "stack"`, "does not read the blueprint media", `never says "jellyfin"`, "no plan they said yes to"} {
		if !strings.Contains(got, want) {
			t.Errorf("misses %q, want %q", got, want)
		}
	}
}

// Only the commander knows the blueprints' areas; the operator knows how to
// set one up; the others hear nothing of them.
func TestWhoKnowsTheBlueprints(t *testing.T) {
	got, err := (&agentSet{files: agents.PlatformFiles(), units: map[string][]agents.Agent{}}).All(context.Background())
	if err != nil || len(got) < 7 {
		t.Fatalf("%d agents, %v", len(got), err)
	}
	for _, a := range got {
		sys := agents.System(a, "example.com")
		finds, builds := strings.Contains(sys, "find_blueprints. The areas:\n- "), strings.Contains(sys, "Blueprints say how")
		if finds != (a.Name == agents.CommanderName) || builds != (a.Name == agents.OperatorName) {
			t.Errorf("%s: finds %v, builds %v", a.Name, finds, builds)
		}
	}
}
