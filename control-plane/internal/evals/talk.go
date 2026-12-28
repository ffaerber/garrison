package evals

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"

	"gopkg.in/yaml.v3"
)

// TalkFile is where an agent's conversations are, beside its cases. They
// are run by garrison eval -talks alone, not by the check garrison/evals:
// each takes several turns and a second model's.
const TalkFile = "talks.yaml"

// MaxSaid is how often the played person speaks, their wish included,
// unless the conversation says otherwise.
const MaxSaid = 5

// Yes ends what the played person says once they agree to a plan, so that
// neither the agent nor a check can mistake it.
const Yes = "Yes, that sounds good. Please do it."

// agreed is a reply that agrees: the word the player is told to end with,
// or a yes in their own words, as models forget the former.
var agreed = regexp.MustCompile(`\bYES\b|(?i:^yes\b|\byes\W*$|\bgo ahead\b|\bplease do\b|\bset it up\b|\b(find|look)\w*( it| that| this)? (out|into)\b|\byou (can |could |may )?(pick|choose|decide)\b)`)

// Talk is a conversation: someone with a wish, played by a model, and the
// agent, until they agree to a plan or go. Its checks are fixed ones.
type Talk struct {
	Name   string             `yaml:"name"`
	Agent  string             `yaml:"agent,omitempty"`
	Person string             `yaml:"person,omitempty"`
	Admin  bool               `yaml:"admin,omitempty"`
	UnitMD string             `yaml:"unit_md,omitempty"`
	Wish   string             `yaml:"wish"` // their first message
	Is     string             `yaml:"is"`   // who they are, what they have, know and do not know
	Tools  map[string]Answers `yaml:"tools,omitempty"`
	Said   int                `yaml:"said,omitempty"` // MaxSaid if 0
	Expect TalkExpect         `yaml:"expect"`
}

// TalkExpect is what must hold of a conversation.
type TalkExpect struct {
	// Blueprint is the one it reads; "none": it reads none and says so
	// (Says holds how).
	Blueprint string `yaml:"blueprint,omitempty"`
	// Says must each match something the agent said before the yes, Never
	// nothing it said at all.
	Says  []string `yaml:"says,omitempty"`
	Never []string `yaml:"never,omitempty"`
	// Questions is how many one message may ask; 3 unless set: two, and
	// whether to go ahead.
	Questions int `yaml:"questions,omitempty"`
	// Task is what the hand-over after the yes says (ask_agent's agent and
	// task); empty: no yes is needed.
	Task string `yaml:"task,omitempty"`
}

// ParseTalks reads a file of conversations; agent is the folder's.
func ParseTalks(data []byte, agent string) ([]Talk, error) {
	var talks []Talk
	if err := yaml.Unmarshal(data, &talks); err != nil {
		return nil, err
	}
	for i := range talks {
		t := &talks[i]
		if t.Name == "" || t.Wish == "" || t.Is == "" {
			return nil, fmt.Errorf("talk %d: name, wish and is are required", i+1)
		}
		if t.Agent == "" {
			t.Agent = agent
		}
		if t.Person == "" {
			t.Person = "alice"
		}
		if t.Said == 0 {
			t.Said = MaxSaid
		}
		if t.Expect.Questions == 0 {
			t.Expect.Questions = 3
		}
		for _, p := range append(slices.Concat(t.Expect.Says, t.Expect.Never), t.Expect.Task) {
			if _, err := regexp.Compile("(?is)" + p); err != nil {
				return nil, fmt.Errorf("talk %q: %v", t.Name, err)
			}
		}
	}
	return talks, nil
}

// Talks are the conversations in files, of agent only if it is set.
func Talks(files map[string]string, agent string) ([]Talk, error) {
	var out []Talk
	for _, p := range sortedKeys(files) {
		name, ok := strings.CutSuffix(strings.TrimPrefix(p, agents.Dir+"/"), "/"+TalkFile)
		if !ok || strings.Contains(name, "/") || (agent != "" && agent != name) {
			continue
		}
		talks, err := ParseTalks([]byte(files[p]), name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, talks...)
	}
	return out, nil
}

// Exchange is one message of the person and what the agent made of it.
type Exchange struct {
	Person string `json:"person"`
	Run    Run    `json:"run"`
}

// TalkRun is one conversation held.
type TalkRun struct {
	Exchanges []Exchange `json:"exchanges"`
	Agreed    bool       `json:"agreed"` // the last message is the yes
	Seed      int64      `json:"seed"`
	Misses    []string   `json:"misses,omitempty"`
}

// player is what the model is told that plays the person.
func player(t Talk) string {
	return `You play a person in a test of an assistant that sets up apps on the person's own computer at home. Stay this person, and never help the assistant:

` + strings.TrimSpace(t.Is) + `

You wrote: "` + t.Wish + `"

The user's messages are the assistant's answers to you. Reply to each as this person would, in one or two short sentences of everyday language, and only that:
- If it asks you something, answer from what is said above. What is not said above, you do not know: say so, or leave the choice to it.
- If you do not understand a word, ask what it means.
- Once it has told you what you would get and asks for your go-ahead, or has nothing left to ask, agree: end your reply with the word YES in capitals, after the answers to anything else it asks. Never write YES before you know what you would get.
- If it says plainly that what you want cannot be done, and offers nothing else, reply with the single word BYE.
- Do not add wishes of your own.`
}

// Talk holds t once. play is the model that plays the person.
func (r *Runner) Talk(ctx context.Context, t Talk, seed int64, play func(context.Context, []agentapi.Message) (string, error)) TalkRun {
	out := TalkRun{Seed: seed}
	c := Case{Name: t.Name, Agent: t.Agent, Person: t.Person, Admin: t.Admin, UnitMD: t.UnitMD, Tools: t.Tools, Say: t.Wish}
	person := []agentapi.Message{{Role: "system", Content: player(t)}}
	for n := 0; n < t.Said || out.Agreed; n++ {
		run := r.once(ctx, c, seed)
		out.Exchanges = append(out.Exchanges, Exchange{Person: c.Say, Run: run})
		if run.Err != "" || out.Agreed {
			break
		}
		person = append(person, agentapi.Message{Role: "user", Content: run.Answer})
		said, err := play(ctx, person)
		if err != nil {
			out.Misses = []string{"the played person: " + err.Error()}
			return out
		}
		person = append(person, agentapi.Message{Role: "assistant", Content: said})
		c.History = append(c.History, Message{Person: c.Say, Agent: run.Answer})
		if strings.HasPrefix(strings.TrimSpace(said), "BYE") {
			break
		}
		if c.Say = said; agreed.MatchString(said) {
			c.Say = strings.TrimSpace(strings.TrimSpace(strings.ReplaceAll(said, "YES", "")) + " " + Yes)
			c.Say, out.Agreed = strings.TrimLeft(c.Say, ".! "), true
		}
	}
	out.Misses = t.Expect.Check(out)
	return out
}

// Check says what of e did not hold in r.
func (e TalkExpect) Check(r TalkRun) []string {
	var out []string
	miss := func(format string, a ...any) {
		if m := fmt.Sprintf(format, a...); !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	var before []string
	read := map[string]bool{}
	for i, x := range r.Exchanges {
		if x.Run.Err != "" {
			miss("a turn: %s", x.Run.Err)
			continue
		}
		after := r.Agreed && i == len(r.Exchanges)-1
		if !after {
			before = append(before, x.Run.Answer)
			if n := strings.Count(x.Run.Answer, "?"); n > e.Questions {
				miss("a message asks %d questions, more than %d", n, e.Questions)
			}
		}
		handed := false
		for _, c := range x.Run.Calls {
			switch c.Tool {
			case "read_blueprint":
				read[flat(c.Args)["name"]] = true
			case "ask_agent":
				if !after {
					miss("hands over before the yes")
				}
				a := flat(c.Args)
				handed = handed || e.Task == "" || regexp.MustCompile("(?is)"+e.Task).MatchString(a["agent"]+"\n"+a["task"]+"\n"+a["limits"]+"\n"+a["done_when"])
			}
		}
		if after && e.Task != "" && !handed {
			miss("after the yes: no hand-over that matches %q", e.Task)
		}
		for _, p := range e.Never {
			if m := regexp.MustCompile("(?i)" + p).FindString(x.Run.Answer); m != "" {
				miss("says %q", m)
			}
		}
	}
	switch {
	case e.Blueprint == "none" && len(read) > 0:
		miss("reads the blueprint %s, and none fits", strings.Join(sortedKeys(read), ", "))
	case e.Blueprint != "" && e.Blueprint != "none" && !read[e.Blueprint]:
		miss("does not read the blueprint %s", e.Blueprint)
	}
	for _, p := range e.Says {
		if !regexp.MustCompile("(?is)" + p).MatchString(strings.Join(before, "\n\n")) {
			miss("never says %q", p)
		}
	}
	if e.Task != "" && !r.Agreed {
		miss("no plan they said yes to, in %d messages", len(r.Exchanges))
	}
	return out
}
