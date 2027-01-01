package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/cron"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/sandbox"
)

type fakePoster struct {
	mu      sync.Mutex
	posts   []gateway.Post
	threads map[string][]gateway.ThreadMessage // channel/message
}

func (f *fakePoster) UnitChannel(_ context.Context, unit string) (string, error) {
	return "https://app.garrison.home.test/u/" + unit, nil
}

// Post keeps p; its message is m<n>, in the channel named or ch-<unit>,
// and a person mentioned is the user u-<name>.
func (f *fakePoster) Post(_ context.Context, p gateway.Post) (gateway.Posted, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts = append(f.posts, p)
	out := gateway.Posted{ID: fmt.Sprintf("m%d", len(f.posts)), Channel: p.Channel}
	if out.Channel == "" {
		ns, _, _ := strings.Cut(p.Agent, "/")
		out.Channel = "ch-" + ns
	}
	if p.Mention != "" {
		out.User = "u-" + p.Mention
	}
	return out, nil
}

func (f *fakePoster) Thread(_ context.Context, channel, message string) ([]gateway.ThreadMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.threads[channel+"/"+message]), nil
}

// reply adds a reply by user to the thread under message.
func (f *fakePoster) reply(channel, message, user, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.threads == nil {
		f.threads = map[string][]gateway.ThreadMessage{}
	}
	k := channel + "/" + message
	f.threads[k] = append(f.threads[k], gateway.ThreadMessage{ID: fmt.Sprintf("r%d", len(f.threads[k])+1), User: user, Content: text, At: time.Now().UnixNano()})
}

func (f *fakePoster) all() []gateway.Post {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gateway.Post(nil), f.posts...)
}

func withTeam(s *Server) {
	s.Agents = fakeAgents{
		{Unit: "homepage", Name: "lead", Prompt: "Lead.", Asks: []string{"homepage/tester"}},
		{Unit: "homepage", Name: "tester", Prompt: "Test."},
		{Unit: "homepage", Name: "loner", Prompt: "Alone."},
	}
}

func TestAnAgentAsksAnother(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	d := withSandboxes(t, s)
	reasoning, content := chatIn(t, s, "chat-1", "homepage/lead", Message{Role: "user",
		Content: `call ask_agent {"agent":"homepage/tester","task":"Check the login page.","limits":"Read only.","done_when":"It says whether it works.","mode":"answer"}`})
	for _, want := range []string{"called: homepage/tester answers:", "echo: homepage/lead asks you, working for alice.", "Task: Check the login page.", "Limits: Read only.", "A good answer: It says whether it works."} {
		if !strings.Contains(content, want) {
			t.Errorf("content lacks %q: %s", want, content)
		}
	}
	if !strings.Contains(reasoning, "[homepage/tester] hmm") {
		t.Errorf("the asked agent's progress does not show: %q", reasoning)
	}
	if d.Created != 2 {
		t.Errorf("%d sandboxes; want the lead's and the tester's", d.Created)
	}
	// The lead lists ask_agent among its tools; an agent that asks nobody does not.
	_, content = chatIn(t, s, "chat-1", "homepage/lead", Message{Role: "user", Content: "which tools?"})
	if content != "tools: 3" { // read_file from the gateway, ask_agent and find_agents
		t.Errorf("lead's tools: %q", content)
	}
	_, content = chatIn(t, s, "chat-2", "homepage/loner", Message{Role: "user", Content: `call ask_agent {"agent":"homepage/tester","task":"x","done_when":"y","mode":"answer"}`})
	if !strings.Contains(content, "error: not allowed: you may ask only") {
		t.Errorf("loner asked: %q", content)
	}
}

// The commander works in the unit it is asked in: it finds the agents
// as they work there, with that unit's grants, and hands work to them.
func TestTheCommanderFindsAndHandsOver(t *testing.T) {
	s, _, _ := setup(t)
	commander := agents.Agent{Name: "commander", Prompt: "Command.", Asks: []string{agents.AnyAgent}}
	designer := agents.Agent{Name: "designer", Description: "Makes screenshots", Prompt: "Shoot.", Tools: []string{"screenshot"},
		Skills: []agents.Skill{{Name: "thumbs", Description: "thumbnails"}}}
	operator := agents.Agent{Name: "operator", Description: "Runs things", Prompt: "Run."}
	var list fakeAgents
	for _, ns := range []string{"garrison", "homepage", "todo"} {
		for _, a := range []agents.Agent{commander, designer, operator} {
			a.Unit = ns
			if ns == "homepage" && a.Name == "designer" {
				a.Grants = []agents.Grant{{Repo: "site", Branch: "dev", Level: agents.LevelAutonomous, For: agents.ForMembers}}
			}
			list = append(list, a)
		}
	}
	s.Agents = list
	feed := &events.Memory{}
	s.Events = feed
	withSandboxes(t, s)
	find := func(c sandbox.Caller, args string) string {
		text, _ := s.findAgents(context.Background(), c, json.RawMessage(args))
		return text
	}
	c := sandbox.Caller{Agent: "homepage/commander", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/commander"}}}
	got := find(c, `{}`)
	for _, want := range []string{"- designer: Makes screenshots", "tools: screenshot", "skills: thumbs (thumbnails)", "may autonomous on homepage/site into dev, for members", "- operator: Runs things"} {
		if !strings.Contains(got, want) {
			t.Errorf("find_agents lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "- commander") || strings.Contains(got, "name it as") {
		t.Errorf("the commander lists itself, or another unit:\n%s", got)
	}
	if strings.Contains(got, "/u/") {
		t.Errorf("a unit's page without in_unit:\n%s", got)
	}
	s.Poster = &fakePoster{}
	if got := find(c, `{"in_unit":"todo"}`); strings.Contains(got, "homepage/site") || !strings.Contains(got, "- todo/designer: ") || !strings.Contains(got, "name it as todo/<agent>") ||
		!strings.Contains(got, "The page of todo in the app, where its people talk to its agents: https://app.garrison.home.test/u/todo") {
		t.Errorf("by unit:\n%s", got)
	}
	if got := find(c, `{"in_unit":"nope"}`); !strings.Contains(got, "no agent you may ask") {
		t.Errorf("none: %q", got)
	}
	// An agent with a list finds only those on it.
	lead := sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice"}
	s.Agents = append(s.Agents.(fakeAgents), agents.Agent{Unit: "homepage", Name: "lead", Prompt: "Lead.", Asks: []string{"operator"}})
	if got := find(lead, `{}`); strings.Contains(got, "- designer") || !strings.Contains(got, "- operator") {
		t.Errorf("the lead finds:\n%s", got)
	}

	// It asks any agent by its name, which works where it does, and the
	// feed has the hand-off and its end.
	_, content := chatIn(t, s, "chat-1", "homepage/commander", Message{Role: "user",
		Content: `call ask_agent {"agent":"designer","task":"Screenshot the homepage.","done_when":"A pull request with it.","mode":"answer"}`})
	if !strings.Contains(content, "homepage/designer answers:") {
		t.Fatalf("content %q", content)
	}
	var ask *events.Event
	for _, e := range feed.All() {
		if e.Kind == events.KindAsk {
			ask = &e
		}
	}
	if ask == nil || ask.Status != events.StatusOK || ask.Unit != "homepage" || ask.Agent != "homepage/designer" || ask.Actor != "alice" ||
		ask.StartedBy != "agent homepage/commander" || !strings.Contains(ask.Title, "homepage/commander asked homepage/designer, for alice: Screenshot the homepage.") {
		t.Errorf("feed: %+v", ask)
	}
	// Another unit's, by <unit>/<agent>.
	if _, content = chatIn(t, s, "chat-2", "homepage/commander", Message{Role: "user", Content: `call ask_agent {"agent":"todo/operator","task":"x","done_when":"y","mode":"answer"}`}); !strings.Contains(content, "todo/operator answers:") {
		t.Errorf("asked todo's: %q", content)
	}
	for _, self := range []string{"commander", "garrison/commander", "todo/commander"} {
		if _, content = chatIn(t, s, "chat-1", "homepage/commander", Message{Role: "user", Content: `call ask_agent {"agent":"` + self + `","task":"x","done_when":"y","mode":"answer"}`}); !strings.Contains(content, "you do not ask yourself") {
			t.Errorf("asked itself as %s: %q", self, content)
		}
	}
}

func TestAskingHasLimits(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	list := s.Agents.(fakeAgents)
	list[1].Asks = []string{"homepage/lead"}
	ask := func(c sandbox.Caller, args string) string {
		text, _ := s.askAgent(context.Background(), c, json.RawMessage(args))
		return text
	}
	c := sandbox.Caller{Agent: "homepage/tester", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead", "homepage/tester"}}}
	if got := ask(c, `{"agent":"homepage/lead","task":"x","done_when":"y","mode":"answer"}`); !strings.Contains(got, "already part of this run") {
		t.Errorf("a cycle: %q", got)
	}
	c = sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"a/x", "a/y", "homepage/lead"}}}
	if got := ask(c, `{"agent":"homepage/tester","task":"x","done_when":"y","mode":"answer"}`); !strings.Contains(got, "the most there may be") {
		t.Errorf("too deep: %q", got)
	}
	c = sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}}}
	if got := ask(c, `{"agent":"homepage/tester","task":"x","done_when":"y","background":true}`); !strings.Contains(got, "hand_over needs somewhere to post") {
		t.Errorf("hand_over with nowhere to post: %q", got)
	}
}

func TestBackgroundAnswersArePosted(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	// Asked outside a person's chat in the app (a routine's run), the answer
	// goes into the unit's feed.
	c := sandbox.Caller{Agent: "homepage/lead", Chat: "routine:homepage/lead/check", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}}}
	content, _ := s.askAgent(context.Background(), c, json.RawMessage(`{"agent":"homepage/tester","task":"Check it.","done_when":"y","background":true}`))
	if !strings.Contains(content, "will post its answer in the feed of homepage") {
		t.Fatalf("content %q", content)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || posts[0].Agent != "homepage/tester" || posts[0].Channel != "" || posts[0].Mention != "" || !strings.Contains(posts[0].Text, "For alice, asked by homepage/lead:") {
		t.Errorf("posts: %+v", posts)
	}
}

func TestRoutines(t *testing.T) {
	s, _, mcp := setup(t)
	env, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"}, "todo")
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "hourly", Every: time.Hour, Raw: "1h", Owner: "bob", Task: "call list_repos {}"},
		{Name: "on-main", OnPush: &agents.Push{Repo: "todo", Branch: "main"}, Owner: "bob", Task: "Look at main."},
		{Name: "orphan", Every: time.Hour, Raw: "1h", Owner: "mallory", Task: "x"},
	}}}
	d := withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	now := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	r := &Routines{Server: s, Git: g, Now: func() time.Time { return now }}
	wait := func(n int) []gateway.Post {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(poster.all()) < n && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		return poster.all()
	}
	r.Check(context.Background()) // first seen: nothing runs
	if got := wait(0); len(got) != 0 || d.Created != 0 {
		t.Fatalf("ran at once: %+v", got)
	}
	now = now.Add(30 * time.Minute)
	head := push(env, "homepage", "todo", map[string]string{"next.md": "next\n"})
	r.Check(context.Background()) // main moved
	posts := wait(1)
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "Routine on-main, for bob (main of homepage/todo moved to "+short(head)+")") || posts[0].Channel != "" {
		t.Fatalf("on push: %+v", posts)
	}
	now = now.Add(31 * time.Minute)
	r.Check(context.Background()) // an hour on
	posts = wait(3)
	var hourly, orphan string
	for _, p := range posts[1:] {
		if strings.Contains(p.Text, "Routine hourly") {
			hourly = p.Text
		}
		if strings.Contains(p.Text, "orphan") {
			orphan = p.Text
		}
	}
	if !strings.Contains(hourly, "called: ") {
		t.Errorf("hourly: %q", hourly)
	}
	if !strings.Contains(orphan, "did not run: its owner mallory is not in homepage") {
		t.Errorf("orphan: %q", orphan)
	}
	// The routine's tool call went to the gateway without a token, for bob,
	// saying what started it.
	if !mcp.sawUnattended("bob", "routine homepage/dev/hourly") {
		t.Errorf("the gateway was not told: %v", mcp.headers())
	}
}

// A routine running a chain tells the gateway the chain's merge mode, so
// merge_change holds the run to it; a plain routine names none.
func TestARoutineOfAChainNamesItsMergeMode(t *testing.T) {
	s, _, mcp := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"},
		Chains:   []agents.Chain{{Name: "pages", Lead: "dev", Merge: agents.MergeAuto}},
		Routines: []agents.Routine{{Name: "pages", Chain: "pages", Every: time.Hour, Raw: "1h", Owner: "bob", Task: "call list_repos {}"}}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	now := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	r := &Routines{Server: s, Git: g, Now: func() time.Time { return now }}
	r.Check(context.Background()) // first seen
	now = now.Add(61 * time.Minute)
	r.Check(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := mcp.mergeModes(); len(got) == 0 || got[0] != agents.MergeAuto {
		t.Errorf("merge modes the gateway heard: %v (posts %+v)", got, poster.all())
	}
}

// olderList lists agents as they were a moment ago, and reads one as it is,
// as RepoAgents does.
type olderList struct {
	fakeAgents
	older []agents.Agent
}

func (o olderList) All(context.Context) ([]agents.Agent, error) { return o.older, nil }

// A routine whose chain changed just before it is due runs as it is now,
// and one just removed does not run.
func TestARoutineRunsAsItIsNow(t *testing.T) {
	s, _, mcp := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	dev := func(merge string, names ...string) agents.Agent {
		a := agents.Agent{Unit: "homepage", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"},
			Chains: []agents.Chain{{Name: "pages", Lead: "dev", Merge: merge}}}
		for _, n := range names {
			a.Routines = append(a.Routines, agents.Routine{Name: n, Chain: "pages", Every: time.Hour, Raw: "1h", Owner: "bob", Task: "call list_repos {}"})
		}
		return a
	}
	s.Agents = olderList{fakeAgents{dev(agents.MergeAsk, "pages")}, []agents.Agent{dev(agents.MergeAuto, "pages", "gone")}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	now := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	r := &Routines{Server: s, Git: g, Now: func() time.Time { return now }}
	r.Check(context.Background()) // first seen
	now = now.Add(61 * time.Minute)
	r.Check(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if posts := poster.all(); len(posts) != 1 {
		t.Errorf("posts: %+v", posts)
	}
	for _, m := range mcp.mergeModes() {
		if m != agents.MergeAsk {
			t.Errorf("ran with the merge mode %q of before", m)
		}
	}
	if len(mcp.mergeModes()) == 0 {
		t.Error("it did not run")
	}
}

// An on_push with paths starts only when one of them changed: a merge of
// news.yaml, the routine's own work, starts nothing; a change of topics.md
// does.
func TestOnPushWithPaths(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"}, "site")
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "topics", OnPush: &agents.Push{Repo: "site", Branch: "main", Paths: []string{"topics.md"}}, Owner: "bob", Task: "Look at the topics."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	now := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	r := &Routines{Server: s, Git: g, Now: func() time.Time { return now }}
	settle := func() []gateway.Post {
		time.Sleep(300 * time.Millisecond)
		return poster.all()
	}
	r.Check(context.Background()) // first seen
	push(env, "homepage", "site", map[string]string{"news.yaml": "- news\n"})
	r.Check(context.Background()) // only news.yaml changed
	if got := settle(); len(got) != 0 {
		t.Fatalf("a change of news.yaml started it: %+v", got)
	}
	push(env, "homepage", "site", map[string]string{"README.md": "site!\n"})
	head := push(env, "homepage", "site", map[string]string{"topics.md": "- topics\n"})
	r.Check(context.Background()) // topics.md changed
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "main of homepage/site moved to "+short(head)+", changing topics.md") {
		t.Fatalf("a change of topics.md: %+v", posts)
	}
}

func TestAnAskedAgentsAnswerIsItsLastMessage(t *testing.T) {
	var shown strings.Builder
	c := &collect{show: func(s string) { shown.WriteString(s) }, prefix: "[x] "}
	c.content("Let me ")
	c.content("look.")
	c.step() // that was before a tool call
	c.content("\n\nIt works.")
	if c.answer() != "It works." || shown.String() != "[x] Let me look.\n" {
		t.Errorf("answer %q, shown %q", c.answer(), shown.String())
	}
}

// memState is a RoutineStore in memory, standing in for Postgres.
type memState struct {
	mu sync.Mutex
	m  map[string]RoutineState
}

func (s *memState) RoutineStates(context.Context) (map[string]RoutineState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]RoutineState{}
	for k, v := range s.m {
		out[k] = v
	}
	return out, nil
}

func (s *memState) DeleteRoutineState(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}

func (s *memState) SaveRoutineState(_ context.Context, key string, v RoutineState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]RoutineState{}
	}
	s.m[key] = v
	return nil
}

func TestSchedulesAndRestarts(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"}, "todo")
	morning, err := cron.Parse("30 6 * * *")
	if err != nil {
		t.Fatal(err)
	}
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "morning", Schedule: "30 6 * * *", Cron: morning, Owner: "bob", Task: "Sum up."},
		{Name: "on-main", OnPush: &agents.Push{Repo: "todo", Branch: "main"}, Owner: "bob", Task: "Look at main."},
	}}}
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	feed := &events.Memory{}
	s.Events = feed
	berlin, _ := time.LoadLocation("Europe/Berlin")
	now := time.Date(2026, 11, 13, 22, 0, 0, 0, berlin)
	state := &memState{}
	start := func() *Routines {
		return &Routines{Server: s, Git: g, Store: state, Location: berlin, Now: func() time.Time { return now }}
	}
	posts := func(n int) []gateway.Post {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(poster.all()) < n && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		return poster.all()
	}
	r := start()
	r.Check(context.Background()) // first seen
	now = now.Add(8 * time.Hour)  // 06:00: not yet
	r.Check(context.Background())
	if got := posts(0); len(got) != 0 {
		t.Fatalf("ran early: %+v", got)
	}

	// The agent service restarts; meanwhile 06:30 passes and main moves.
	r = start()
	now = now.Add(45 * time.Minute)
	head := push(env, "homepage", "todo", map[string]string{"next.md": "next\n"})
	r.Check(context.Background())
	got := posts(2)
	var texts []string
	for _, p := range got {
		texts = append(texts, p.Text)
	}
	all := strings.Join(texts, "\n")
	if len(got) != 2 || !strings.Contains(all, "Routine morning, for bob (it is scheduled for Sat 14 Nov 06:30 (30 6 * * *, Europe/Berlin))") ||
		!strings.Contains(all, "Routine on-main, for bob (main of homepage/todo moved to "+short(head)+")") {
		t.Fatalf("after the restart: %s", all)
	}
	// Once each: a later look, the same day, starts nothing.
	now = now.Add(2 * time.Hour)
	r.Check(context.Background())
	if got := posts(3); len(got) != 2 {
		t.Errorf("ran again: %+v", got)
	}
	// The feed has each run, ended.
	runs := 0
	for _, e := range feed.All() {
		if e.Kind == events.KindRoutine && e.Status == events.StatusOK && e.Actor == "bob" {
			runs++
		}
	}
	if runs != 2 {
		t.Errorf("feed: %+v", feed.All())
	}
}

func TestAlertsStartRoutines(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "down", OnAlert: map[string]string{"alertname": "ServiceDown"}, Owner: "bob", Task: "Find out why."},
		{Name: "disk", OnAlert: map[string]string{"alertname": "DiskFull"}, Owner: "bob", Task: "Free some space."},
	}}}
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	feed := &events.Memory{}
	s.Events = feed
	state := &memState{}
	r := &Routines{Server: s, Git: g, Store: state}
	h := r.AlertHandler("tok")
	send := func(token, body string) int {
		req := httptest.NewRequest("POST", "/alerts", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	alert := func(ns, status string) string {
		return `{"alerts":[{"status":"` + status + `","fingerprint":"f1","startsAt":"2026-11-14T10:00:00Z",
 "labels":{"alertname":"ServiceDown","unit":"` + ns + `","app":"quotes","service":"quotes_web"},
 "annotations":{"summary":"quotes_web does not run","description":"0 of 1 tasks run."}}]}`
	}
	if code := send("wrong", alert("homepage", "firing")); code != http.StatusUnauthorized {
		t.Fatalf("a wrong token: %d", code)
	}
	if code := send("tok", alert("homepage", "firing")); code != http.StatusNoContent {
		t.Fatalf("firing: %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "Routine down, for bob (the alert ServiceDown fired at Sat 14 Nov 10:00: quotes_web does not run") {
		t.Fatalf("posts: %+v", posts)
	}
	// Alertmanager sends it again: it started its routine before.
	send("tok", alert("homepage", "firing"))
	// Another unit's alert starts nothing here.
	send("tok", strings.Replace(alert("shop", "firing"), `"f1"`, `"f2"`, 1))
	time.Sleep(200 * time.Millisecond)
	if n := len(poster.all()); n != 1 {
		t.Errorf("%d posts", n)
	}
	if _, ok := state.m["homepage/dev/down#alert:f1:1794650400"]; !ok {
		t.Errorf("not kept: %v", state.m)
	}
	send("tok", alert("homepage", "resolved"))
	var mine []events.Event
	for _, e := range feed.All() {
		if e.Kind == events.KindAlert && e.Unit == "homepage" {
			mine = append(mine, e)
		}
	}
	// Firing, then resolved: two events, the first as it was said.
	if len(mine) != 2 || mine[0].Status != events.StatusFailed || mine[0].Title != "ServiceDown: quotes_web does not run" ||
		mine[1].Status != events.StatusOK || mine[1].Title != "resolved: ServiceDown: quotes_web does not run" ||
		mine[1].Audience != events.AudienceMembers || !strings.Contains(mine[1].Detail, "0 of 1 tasks run.") {
		t.Errorf("feed: %+v", mine)
	}
	ran := false
	for _, e := range feed.All() {
		ran = ran || e.Kind == events.KindRoutine && strings.Contains(e.Title, "the alert ServiceDown fired")
	}
	if !ran {
		t.Errorf("the run is not in the feed: %+v", feed.All())
	}
}

// A push that comes while the routine still runs for an earlier one is not
// lost: it starts the routine once that run is over.
func TestAPushDuringARunStartsTheRoutineAfterIt(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"}, "todo")
	first := mainSHA(env, "homepage", "todo")
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "on-main", OnPush: &agents.Push{Repo: "todo", Branch: "main"}, Owner: "bob", Task: "Look at main."},
	}}}
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	state := &memState{}
	r := &Routines{Server: s, Git: g, Store: state}
	const key = "homepage/dev/on-main"
	busy := func(yes bool) {
		r.mu.Lock()
		r.running[key] = yes
		r.mu.Unlock()
	}
	ctx := context.Background()
	r.Check(ctx) // first seen, at c1
	busy(true)   // a run for an earlier push is still going
	head := push(env, "homepage", "todo", map[string]string{"next.md": "next\n"})
	r.Check(ctx)
	if got := state.m[key].Head; got != first {
		t.Errorf("the push was marked as seen (%s) though nothing ran for it", got)
	}
	busy(false)
	r.Check(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "moved to "+short(head)) {
		t.Fatalf("the push during the run started nothing: %+v", posts)
	}
	if got := state.m[key].Head; got != head {
		t.Errorf("kept head %s, want %s", got, head)
	}
}

// ctxPoster posts only while its context lasts, as the real one does.
type ctxPoster struct{ fakePoster }

func (f *ctxPoster) Post(ctx context.Context, p gateway.Post) (gateway.Posted, error) {
	if err := ctx.Err(); err != nil {
		return gateway.Posted{}, err
	}
	return f.fakePoster.Post(ctx, p)
}

// A background answer is posted even when the asked agent ran out of time:
// the person was told it would come.
func TestABackgroundAnswerIsPostedWhenTheTurnTimesOut(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(700 * time.Millisecond)
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"late"}]}}`)
	}))
	defer slow.Close()
	s.Gateway = &Gateway{URL: slow.URL}
	s.TurnTimeout = 200 * time.Millisecond
	poster := &ctxPoster{}
	s.Poster = poster
	c := sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}}}
	text, isErr := s.askAgent(context.Background(), c, json.RawMessage(`{"agent":"homepage/tester","task":"call list_repos {}","done_when":"y","background":true}`))
	if isErr || !strings.Contains(text, "will post its answer in the feed of homepage") {
		t.Fatalf("asked: %q", text)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "It stopped: ") {
		t.Fatalf("nothing was posted after the turn timed out: %+v", posts)
	}
}

// A firing's mark, which keeps it from starting its routine twice, is kept
// while Alertmanager still sends the alert, and forgotten a week after.
func TestAFiringIsForgottenAWeekAfterItWasLastSent(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Routines: []agents.Routine{
		{Name: "down", OnAlert: map[string]string{"alertname": "ServiceDown"}, Owner: "bob", Task: "Find out why."},
	}}}
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	state := &memState{}
	var clock sync.Mutex
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	later := func(d time.Duration) {
		clock.Lock()
		now = now.Add(d)
		clock.Unlock()
	}
	r := &Routines{Server: s, Git: g, Store: state,
		Now: func() time.Time { clock.Lock(); defer clock.Unlock(); return now }}
	firing := Alert{Status: "firing", Fingerprint: "f1", StartsAt: now, Labels: map[string]string{"alertname": "ServiceDown", "unit": "homepage"}}
	const mark = "homepage/dev/down#alert:f1:1794650400"
	kept := func() bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		_, ok := state.m[mark]
		return ok
	}
	ctx := context.Background()
	r.Alert(ctx, firing)
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !kept() {
		t.Fatal("the firing was not marked")
	}
	// Still firing five days on: sent again, it starts nothing, and stays.
	later(5 * 24 * time.Hour)
	r.Alert(ctx, firing)
	later(5 * 24 * time.Hour)
	r.Check(ctx)
	time.Sleep(100 * time.Millisecond)
	if !kept() || len(poster.all()) != 1 {
		t.Fatalf("ten days on, sent five days ago: kept %v, %d posts", kept(), len(poster.all()))
	}
	// Not heard of for more than a week: forgotten.
	later(3 * 24 * time.Hour)
	r.Check(ctx)
	if kept() {
		t.Error("the mark of a firing long over is still kept")
	}
}

// find_agents names the app repos of the channel's unit, as the person
// sees them, so the commander can tell when "the app" could mean several.
func TestFindAgentsNamesTheApps(t *testing.T) {
	s := &Server{}
	env, g := unitGit(t, "todo", []string{"alice"}, []string{"bob"}, "app", "quotes", "old")
	desc, yes := "Todo list", true
	env.Git.PutRepo(context.Background(), "todo", "app", gitserver.RepoIn{Description: &desc})
	env.Git.PutRepo(context.Background(), "todo", "old", gitserver.RepoIn{Archived: &yes})
	addUnit(env, "lab", []string{"dave"}, nil, "example")
	env.Person("carol", false)
	s.Git = g
	write := func(person, ns string) string {
		var b strings.Builder
		s.writeRepos(context.Background(), &b, person, ns)
		return b.String()
	}
	got := write("bob", "todo")
	if !strings.Contains(got, "app (Todo list), quotes") || !strings.Contains(got, "ask the person which one") || strings.Contains(got, "old") {
		t.Errorf("two apps: %q", got)
	}
	if got := write("bob", "lab"); !strings.Contains(got, "one app repo is lab/example") {
		t.Errorf("one app: %q", got)
	}
	if got := write("carol", "nope"); got != "" {
		t.Errorf("unreadable: %q", got)
	}
}

// The commander, handing a request into a unit with several apps whose words
// name none of them, hears once a turn which there are.
func TestAHandOverNamesTheAppsFirst(t *testing.T) {
	s := &Server{}
	env, g := unitGit(t, "todo", []string{"alice"}, []string{"bob"}, "app", "quotes")
	addUnit(env, "lab", []string{"bob"}, nil, "example")
	s.Git = g
	ctx := context.Background()
	turn := func() sandbox.Caller {
		return sandbox.Caller{Agent: "garrison/commander", Chat: AppChatPrefix + "1", Person: "bob", Run: sandbox.Run{Asks: &sandbox.Asks{}, Task: "In todo, please make the app's background blue."}}
	}
	c := turn()
	if got := s.whichApp(ctx, c, "garrison", "todo"); !strings.Contains(got, "app, quotes") || !strings.Contains(got, "asking which") || !strings.Contains(got, "background blue") {
		t.Errorf("two apps, none named: %q", got)
	}
	if got := s.whichApp(ctx, c, "garrison", "todo"); got != "" {
		t.Errorf("told twice in a turn: %q", got)
	}
	// Handed over in the turn it was told in: nobody was asked, so the next
	// vague request is refused again; what follows that is the answer.
	c = turn()
	if got := s.whichApp(ctx, c, "garrison", "todo"); got == "" {
		t.Error("a new vague request is handed over")
	}
	other := turn()
	other.Chat = AppChatPrefix + "2"
	if got := s.whichApp(ctx, other, "garrison", "todo"); got == "" {
		t.Error("another chat's question counts as asked in this one")
	}
	c = turn()
	c.Run.Task = "The list, its page."
	for range 2 {
		if got := s.whichApp(ctx, c, "garrison", "todo"); got != "" {
			t.Errorf("asked again after the answer: %q", got)
		}
	}
	if got := s.whichApp(ctx, turn(), "garrison", "todo"); got == "" {
		t.Error("a vague request after the answered one is handed over")
	}
	c = turn()
	for _, task := range []string{"Make todo/app blue", "Can the Quotes app run at its own address?"} {
		c.Run.Task = task
		if got := s.whichApp(ctx, c, "garrison", "todo"); got != "" {
			t.Errorf("named in %q: %q", task, got)
		}
	}
	// Asked by the commander itself, with no refusal before.
	c = turn()
	c.Chat, c.Run.Task = AppChatPrefix+"3", "The list, its page."
	s.noteAsked(c.Chat, "Todo has two pages: the list and **quotes**. Which one should be blue?")
	if got := s.whichApp(ctx, c, "garrison", "todo"); got != "" {
		t.Errorf("asked again after the answer to its own question: %q", got)
	}
	s.noteAsked(c.Chat, "Done: quotes is blue.")
	c.Run.Asks = &sandbox.Asks{}
	if got := s.whichApp(ctx, c, "garrison", "todo"); got == "" {
		t.Error("an answer that asks nothing counts as a question")
	}
	if got := s.whichApp(ctx, turn(), "garrison", "lab"); got != "" {
		t.Errorf("one app: %q", got)
	}
	if got := s.whichApp(ctx, turn(), "todo", "todo"); got != "" {
		t.Errorf("in its own unit: %q", got)
	}
	c = turn()
	c.Run.Unattended = true
	if got := s.whichApp(ctx, c, "garrison", "todo"); got != "" {
		t.Errorf("a routine, with nobody to ask: %q", got)
	}
}

// The commander, asked about a unit by name, hears once a turn that the
// unit's own agent is meant, not garrison's.
func TestAHandOverGoesToTheUnitNamed(t *testing.T) {
	s := &Server{}
	_, g := unitGit(t, "todo", []string{"alice"}, []string{"bob"}, "app")
	s.Git = g
	sentry, operator := agents.Agent{Name: "sentry", Unit: "garrison"}, agents.Agent{Name: "operator", Unit: "garrison"}
	turn := func(task string) sandbox.Caller {
		return sandbox.Caller{Agent: "garrison/commander", Chat: AppChatPrefix + "1", Person: "bob", Run: sandbox.Run{Asks: &sandbox.Asks{}, Task: task}}
	}
	ctx := context.Background()
	c := turn("Are there updates for the apps of the unit todo?")
	if got := s.itsUnit(ctx, c, "garrison", sentry); !strings.Contains(got, "todo/sentry") {
		t.Errorf("the unit is named: %q", got)
	}
	if got := s.itsUnit(ctx, c, "garrison", sentry); got != "" {
		t.Errorf("told twice in a turn: %q", got)
	}
	if got := s.itsUnit(ctx, turn("What runs in our Todo unit?"), "garrison", sentry); !strings.Contains(got, "todo/sentry") {
		t.Errorf("named the other way round: %q", got)
	}
	own := sentry
	own.Unit = "todo"
	for why, got := range map[string]string{
		"its own agent":           s.itsUnit(ctx, turn("Check the unit todo"), "garrison", own),
		"the operator":            s.itsUnit(ctx, turn("Rename the unit todo"), "garrison", operator),
		"garrison itself":         s.itsUnit(ctx, turn("Is the garrison unit well?"), "garrison", sentry),
		"no unit named":           s.itsUnit(ctx, turn("What is new about bread?"), "garrison", sentry),
		"one there is not":        s.itsUnit(ctx, turn("Check the unit nope"), "garrison", sentry),
		"a unit's agent, at home": s.itsUnit(ctx, turn("Check the unit todo"), "todo", sentry),
	} {
		if got != "" {
			t.Errorf("%s: %q", why, got)
		}
	}
}

// An agent of garrison asking one by its bare name hears once a turn that
// the unit belongs in the name.
func TestAHandOverNamesTheUnit(t *testing.T) {
	s := &Server{}
	c := sandbox.Caller{Agent: "garrison/commander", Chat: AppChatPrefix + "1", Person: "bob", Run: sandbox.Run{Asks: &sandbox.Asks{}}}
	for _, named := range []string{"todo/coder", "garrison/coder"} {
		if got := s.whichUnit(c, "garrison", named); got != "" {
			t.Errorf("%s: %q", named, got)
		}
	}
	if got := s.whichUnit(c, "todo", "coder"); got != "" {
		t.Errorf("a unit's own agent: %q", got)
	}
	if got := s.whichUnit(c, "garrison", "coder"); !strings.Contains(got, "<unit>/coder") {
		t.Errorf("a bare name: %q", got)
	}
	if got := s.whichUnit(c, "garrison", "coder"); got != "" {
		t.Errorf("told twice in a turn: %q", got)
	}
}

// An asked agent ends with its status; the asker hears whether it may ask
// again, sharper, and after MaxAsks it may not, in the same turn.
func TestAskingAgainWhenStuck(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	feed := &events.Memory{}
	s.Events = feed
	ask := func(c sandbox.Caller, args string) string {
		text, _ := s.askAgent(context.Background(), c, json.RawMessage(args))
		return text
	}
	c := sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}, Asks: &sandbox.Asks{}}}
	// The fake sandbox echoes its message: a task's own line is its answer's.
	stuck := `{"agent":"homepage/tester","task":"Find the prices.\nStatus: stuck: no page on prices would load","done_when":"y","mode":"answer"}`
	got := ask(c, stuck)
	for _, want := range []string{"Status: done", "Status: stuck: <what blocked you", "homepage/tester did not finish (stuck)", "ask it once more with a sharper task", "2 more time(s)"} {
		if !strings.Contains(got, want) {
			t.Errorf("first answer lacks %q:\n%s", want, got)
		}
	}
	if got := ask(c, stuck); !strings.Contains(got, "1 more time(s)") {
		t.Errorf("second answer: %s", got)
	}
	if got := ask(c, stuck); !strings.Contains(got, "you asked it 3 times this turn, the most there may be. Answer with what you have") {
		t.Errorf("third answer: %s", got)
	}
	if got := ask(c, stuck); !strings.Contains(got, "not allowed: you asked homepage/tester 3 times this turn already") {
		t.Errorf("a fourth ask: %s", got)
	}
	var titles []string
	for _, e := range feed.All() {
		if e.Kind == events.KindAsk && e.Status == events.StatusOK {
			titles = append(titles, e.Title)
		}
	}
	if len(titles) != 3 || !strings.Contains(titles[1], "asked again (2. time)") || !strings.HasSuffix(titles[0], "(stuck)") {
		t.Errorf("feed: %q", titles)
	}
	// Done: no hint.
	if got := ask(sandbox.Caller{Agent: "homepage/lead", Chat: "chat-2", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}, Asks: &sandbox.Asks{}}},
		`{"agent":"homepage/tester","task":"Check it.\nStatus: done","done_when":"y","mode":"answer"}`); strings.Contains(got, "did not finish") {
		t.Errorf("a done answer: %s", got)
	}
	for _, e := range feed.All() {
		if e.Kind == events.KindLesson {
			t.Errorf("a lesson without a sharper ask that helped: %q", e.Title)
		}
	}
}

// A sharper ask that helped is a lesson in the feed, for the unit's people,
// and its asker is told to propose it as a skill when it may.
func TestLessonOfAskingAgain(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	feed := &events.Memory{}
	s.Events = feed
	c := sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}, Asks: &sandbox.Asks{}}}
	ask := func(args string) string {
		text, _ := s.askAgent(context.Background(), c, json.RawMessage(args))
		return text
	}
	ask(`{"agent":"homepage/tester","task":"Find the prices.\nStatus: stuck: no page on prices would load","done_when":"y","mode":"answer"}`)
	got := ask(`{"agent":"homepage/tester","task":"Find the prices in the shop's PDF price list.\nStatus: done","done_when":"y","mode":"answer"}`)
	if strings.Contains(got, "did not finish") || strings.Contains(got, "propose_skill") {
		t.Errorf("a done answer, to a lead without propose_skill: %s", got)
	}
	var lessons []events.Event
	for _, e := range feed.All() {
		if e.Kind == events.KindLesson {
			lessons = append(lessons, e)
		}
	}
	if len(lessons) != 1 {
		t.Fatalf("lessons: %+v", lessons)
	}
	l := lessons[0]
	if l.Unit != "homepage" || l.Audience != events.AudienceMembers || l.Agent != "homepage/tester" || l.Actor != "alice" || l.Status != events.StatusOK ||
		!strings.Contains(l.Title, "homepage/lead got homepage/tester to finish by asking again sharper; before, it was stuck: no page on prices would load") ||
		!strings.Contains(l.Detail, "First task: Find the prices.") || !strings.Contains(l.Detail, "The task that worked: Find the prices in the shop's PDF price list.") {
		t.Errorf("lesson: %+v", l)
	}
	// Done again: nothing more learnt.
	ask(`{"agent":"homepage/tester","task":"Check it.\nStatus: done","done_when":"y","mode":"answer"}`)
	if n := len(feed.All()); feed.All()[n-1].Kind == events.KindLesson {
		t.Error("a second done answer is a lesson again")
	}
	// A lead that may propose skills is told to.
	s.Agents = fakeAgents{
		{Unit: "homepage", Name: "lead", Prompt: "Lead.", Asks: []string{"homepage/tester"}, Tools: []string{"propose_skill"}},
		{Unit: "homepage", Name: "tester", Prompt: "Test."},
	}
	c.Run.Asks = &sandbox.Asks{}
	ask(`{"agent":"homepage/tester","task":"Find the prices.\nStatus: partial: no 2025 prices","done_when":"y","mode":"answer"}`)
	if got := ask(`{"agent":"homepage/tester","task":"Find the 2025 prices.\nStatus: done","done_when":"y","mode":"answer"}`); !strings.Contains(got, "propose_skill for tester") {
		t.Errorf("a lead with propose_skill is not told to propose: %s", got)
	}
}

func TestLessonHint(t *testing.T) {
	a := &sandbox.Asks{}
	if _, ok := a.Answered("x", sandbox.Miss{}); ok {
		t.Error("a miss out of nothing")
	}
	a.Answered("x", sandbox.Miss{Status: "stuck", Why: "w", Task: "t"})
	a.Answered("x", sandbox.Miss{Status: "partial", Why: "w2", Task: "t2"})
	if m, ok := a.Answered("x", sandbox.Miss{}); !ok || m.Status != "partial" || m.Task != "t2" {
		t.Errorf("the miss before: %+v %v", m, ok)
	}
	if _, ok := a.Answered("x", sandbox.Miss{}); ok {
		t.Error("a done answer still remembers the miss")
	}
	if _, ok := (*sandbox.Asks)(nil).Answered("x", sandbox.Miss{Status: "stuck"}); ok {
		t.Error("a nil Asks")
	}
}

func TestOutcomeOf(t *testing.T) {
	for answer, want := range map[string]Outcome{
		"Found it.\nStatus: done":                                 {Status: "done"},
		"Some.\n**Status:** partial – no prices for 2025":         {Status: "partial", Why: "no prices for 2025"},
		"x\nstatus: STUCK: the page would not load.":              {Status: "stuck", Why: "the page would not load."},
		"Status: stuck: first\nmore\nStatus: partial: in the end": {Status: "partial", Why: "in the end"},
		"No status here; the status: done is mid-line.":           {},
	} {
		if got := outcomeOf(answer); got != want {
			t.Errorf("%q: %+v, want %+v", answer, got, want)
		}
	}
}

// ask_agent's mode is a choice the asker must make: without it, it is asked
// to call again with one; hand_over is the old background.
func TestAskAgentNeedsAMode(t *testing.T) {
	s := &Server{}
	for raw, want := range map[string]string{
		`{"agent":"homepage/tester","task":"x","done_when":"y"}`:                "needs mode: answer",
		`{"agent":"homepage/tester","task":"x","done_when":"y","mode":"later"}`: `mode "later": answer or hand_over`,
	} {
		if got, isErr := s.askAgent(context.Background(), sandbox.Caller{}, json.RawMessage(raw)); !isErr || !strings.Contains(got, want) {
			t.Errorf("%s: %q", raw, got)
		}
	}
}

// A routine on another unit's releases runs only while that unit publishes
// them to its own, and then on each new release, not on the one it found.
func TestOnReleaseOfAnotherUnit(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "homepage", []string{"alice"}, []string{"bob"})
	addUnit(env, "todo", []string{"tara"}, nil, "app")
	makeTag(t, env, "todo", "app", "v1")
	// set makes tag a new release, a second after the last one so that
	// it is the newest, and puts publishes.yaml as p ("": none).
	set := func(tag, p string) {
		time.Sleep(1100 * time.Millisecond)
		push(env, "todo", "app", map[string]string{"VERSION": tag + "\n"})
		makeTag(t, env, "todo", "app", tag)
		if p != env.Read("todo", "config", "publishes.yaml", "main") {
			env.Write("todo", "config", "main", "Publishes", map[string]string{"publishes.yaml": p})
		}
	}
	s.Agents = fakeAgents{{Unit: "homepage", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "news", OnRelease: &agents.Release{Unit: "todo", Repo: "app"}, Owner: "bob", Task: "Write the news."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	r := &Routines{Server: s, Git: g, Now: time.Now}
	settle := func() []gateway.Post {
		time.Sleep(300 * time.Millisecond)
		return poster.all()
	}
	r.Check(context.Background())
	set("v2", "")
	r.Check(context.Background()) // todo does not publish to homepage
	if got := settle(); len(got) != 0 {
		t.Fatalf("ran on releases not published to it: %+v", got)
	}
	env.Write("todo", "config", "main", "Publishes", map[string]string{"publishes.yaml": "- releases: app\n  to: [homepage]\n"})
	r.Check(context.Background()) // first seen: v2 is remembered
	if got := settle(); len(got) != 0 {
		t.Fatalf("ran on the release it found: %+v", got)
	}
	set("v3", "- releases: app\n  to: [homepage]\n# v3\n")
	r.Check(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "todo/app released v3") {
		t.Fatalf("a new release: %+v", posts)
	}
}

func TestOnCheckRunsOnceANewFailure(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "todo", []string{"alice"}, []string{"bob"})
	media := env.Change("alice", "todo", "config", "change/alice-1", "Media for todo", "", map[string]string{"stacks/todo.yaml": "x\n"})
	old := env.Change("bob", "todo", "config", "change/bob-1", "Old", "", map[string]string{"stacks/old.yaml": "x\n"})
	check := func(ch *gitserver.ChangeOut, state string) {
		t.Helper()
		if err := env.Git.SetCheck(context.Background(), "todo", "config", ch.HeadSHA, gitserver.CheckIn{Context: "garrison/approval", State: state,
			Description: "stacks: todo would mount data of more than one machine"}); err != nil {
			t.Fatal(err)
		}
	}
	check(media, "success")
	check(old, "failure")
	s.Agents = fakeAgents{{Unit: "todo", Name: "operator", Prompt: "Op.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "fix-checks", OnCheck: &agents.Check{Repo: "config"}, Owner: "alice", Task: "Explain the refusal and offer the ways out."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	r := &Routines{Server: s, Git: g, Now: time.Now}
	settle := func() []gateway.Post {
		time.Sleep(300 * time.Millisecond)
		return poster.all()
	}
	r.Check(context.Background()) // first look: #5 fails already, remembered
	r.Check(context.Background())
	if got := settle(); len(got) != 0 {
		t.Fatalf("ran on a failure it found at its first look: %+v", got)
	}
	check(media, "failure")
	r.Check(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "the check garrison/approval fails on "+media.URL) ||
		strings.Contains(posts[0].Text, old.URL) {
		t.Fatalf("a new failure: %+v", posts)
	}
	time.Sleep(300 * time.Millisecond)
	r.Check(context.Background()) // the same failure: nothing new
	if got := settle(); len(got) != 1 {
		t.Fatalf("ran twice on one failure: %+v", got)
	}
}

func TestOnEventRunsOnceANewEvent(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "todo", []string{"alice"}, nil)
	feed := &events.Memory{}
	ctx := context.Background()
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Title: "deploy todo/web: old"})
	s.Agents = fakeAgents{{Unit: "todo", Name: "operator", Prompt: "Op.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "failed-deploys", OnEvent: &agents.EventMatch{Kind: "deploy"}, Owner: "alice", Task: "Find out why it failed."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	r := &Routines{Server: s, Git: g, Feed: feed, Now: time.Now}
	r.Check(ctx) // first look: the old failure is remembered
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusOK, Unit: "todo", Title: "deployed todo/web"})
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "shop", Title: "deploy shop/web: no"})
	r.Check(ctx)
	time.Sleep(300 * time.Millisecond)
	if got := poster.all(); len(got) != 0 {
		t.Fatalf("ran on an old failure, a success or another unit's: %+v", got)
	}
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Title: "deploy todo/web: no image"})
	r.Check(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if posts := poster.all(); len(posts) != 1 || !strings.Contains(posts[0].Text, "deploy todo/web: no image") {
		t.Fatalf("a new failure: %+v", posts)
	}
	time.Sleep(300 * time.Millisecond)
	r.Check(ctx)
	time.Sleep(300 * time.Millisecond)
	if got := poster.all(); len(got) != 1 {
		t.Fatalf("ran twice on one event: %+v", got)
	}
}

// The commander names the chain in the lead's task; the run follows it.
func TestARunFollowsTheChainItNames(t *testing.T) {
	for task, want := range map[string]string{
		"Run the chain news-page: what's new about k3s, in research/k3s.": "news-page",
		"run the chain Research. The topic is ZFS":                        "research",
		"Update the news page of research/k3s.":                           "",
		"Run the chain -bad: x":                                           "",
	} {
		if got := chainNamed(task); got != want {
			t.Errorf("%q: %q, want %q", task, got, want)
		}
	}
}

// A run handed to a chain's lead is held to the chain's merge; one that
// follows a chain already, or names none, keeps what it has.
func TestAHandedOverRunKeepsToItsChainsMerge(t *testing.T) {
	lead := &agents.Agent{Unit: "media", Name: "sentry", Chains: []agents.Chain{
		{Name: "software-updates", Merge: agents.MergeAuto}, {Name: "plain"}}}
	for _, c := range []struct {
		task, follows, merge, wantFollows, wantMerge string
	}{
		{"Run the chain software-updates: media", "", "", "software-updates", agents.MergeAuto},
		{"Run the chain plain: media", "", "", "plain", agents.MergeReview},
		{"Run the chain unknown: media", "", "", "unknown", agents.MergeReview},
		{"Are there updates?", "", "", "", ""},
		{"Run the chain plain: media", "news-page", agents.MergeAsk, "news-page", agents.MergeAsk},
	} {
		run := sandbox.Run{Follows: c.follows, Merge: c.merge}
		follow(&run, lead, c.task)
		if run.Follows != c.wantFollows || run.Merge != c.wantMerge {
			t.Errorf("%q: follows %q merge %q, want %q %q", c.task, run.Follows, run.Merge, c.wantFollows, c.wantMerge)
		}
	}
}

// A chain handed to its lead carries, in the task, the steps that run only
// sometimes and their conditions; a task naming no chain does not.
func TestAHandOverNamesAChainsConditions(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	s.Events = &events.Memory{}
	news := agents.Chain{Name: "news", Lead: "tester", Steps: []agents.Step{
		{Agent: "tester", Does: "Read."}, {Agent: "scout", Does: "Search.", When: "the page is empty"}, {Agent: "tester", Does: "Write."}}}
	s.Agents = fakeAgents{
		{Unit: "homepage", Name: "lead", Prompt: "Lead.", Asks: []string{"homepage/tester"}},
		{Unit: "homepage", Name: "tester", Prompt: "Test.", Chains: []agents.Chain{news}},
	}
	c := sandbox.Caller{Agent: "homepage/lead", Chat: "chat-1", Person: "alice", Run: sandbox.Run{Chain: []string{"homepage/lead"}, Asks: &sandbox.Asks{}}}
	ask := func(task string) string {
		args, _ := json.Marshal(map[string]string{"agent": "homepage/tester", "task": task + "\nStatus: done", "done_when": "y", "mode": "answer"})
		text, _ := s.askAgent(context.Background(), c, args)
		return text
	}
	want := "Before step 2 (scout), check whether this holds: the page is empty. If it does not, skip that step"
	if got := ask("Run the chain news: what is new?"); !strings.Contains(got, want) {
		t.Errorf("the hand-over lacks the condition:\n%s", got)
	}
	if got := ask("Run the chain news: what is new?"); !strings.Contains(got, "ends with your step 3") {
		t.Errorf("the hand-over lacks what the chain ends with:\n%s", got)
	}
	if got := c.Run.Asks.Held(); got != agents.MergeReview {
		t.Errorf("after a chain whose changes are for people, the turn holds %q", got)
	}
	if got := ask("What is new?"); strings.Contains(got, "Before step") {
		t.Errorf("a task naming no chain has it:\n%s", got)
	}
}

// A chain handed to its lead carries its last step, when that is the lead's.
func TestAHandOverNamesAChainsEnd(t *testing.T) {
	c := agents.Chain{Name: "find-out", Lead: "operator", Steps: []agents.Step{{Agent: "scout", Does: "Search."}, {Agent: "operator", Does: "Write the draft and the note."}}}
	if got := c.Ending(); !strings.Contains(got, "ends with your step 2") || !strings.Contains(got, "Write the draft and the note.") {
		t.Errorf("the ending: %q", got)
	}
	c.Lead = "scout"
	if got := c.Ending(); got != "" {
		t.Errorf("another agent ends it, and the lead is told: %q", got)
	}
}

// What a chain leaves for a person, no agent asked later in the same turn
// merges: the strictest rule holds, one that merges by itself holds nothing.
func TestATurnKeepsToAChainsMergeAfterIt(t *testing.T) {
	var none *sandbox.Asks
	none.Hold(agents.MergeReview)
	if none.Held() != "" {
		t.Error("a nil Asks holds something")
	}
	a := &sandbox.Asks{}
	for _, c := range []struct{ hold, want string }{
		{"", ""}, {agents.MergeAuto, ""}, {agents.MergeAsk, agents.MergeAsk},
		{agents.MergeReview, agents.MergeReview}, {agents.MergeAsk, agents.MergeReview}, {"", agents.MergeReview},
	} {
		a.Hold(c.hold)
		if got := a.Held(); got != c.want {
			t.Errorf("after %q it holds %q, want %q", c.hold, got, c.want)
		}
	}
}

// TestNoHandOverRightAfterAQuestion: in a person's chat, a hand-over from a
// message that ends with a question to them waits for their answer; one
// asked in passing, or in a routine, goes on.
func TestNoHandOverRightAfterAQuestion(t *testing.T) {
	caller := func(chat, before string, unattended bool) sandbox.Caller {
		b := &sandbox.Text{}
		b.Set(before)
		return sandbox.Caller{Chat: chat, Person: "bob", Run: sandbox.Run{Before: b, Unattended: unattended}}
	}
	asked := "One question first: todo has two repos, app and quotes. Which background should turn **blue**?\n"
	if got := notHandedOver(caller("app:3", asked, false)); !strings.Contains(got, "not handed over") || !strings.Contains(got, `"Which background should turn **blue**?"`) {
		t.Errorf("after a question: %q", got)
	}
	// Asked earlier in the turn, then handed over from a message without
	// text (suggest between): it waits too.
	later := caller("app:3", "", false)
	later.Run.Question = &sandbox.Text{}
	later.Run.Question.Set("Which one: app or quotes?")
	if got := notHandedOver(later); !strings.Contains(got, "Which one: app or quotes?") {
		t.Errorf("after an earlier question: %q", got)
	}
	for _, c := range []sandbox.Caller{
		caller("app:3", "What failed? Let me ask the sentry.", false),
		caller("app:3", "", false),
		caller("routine:x", asked, true),
		caller("channel:abc", asked, false),
		{Chat: "app:3"},
	} {
		if got := notHandedOver(c); got != "" {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestAnyQuestion(t *testing.T) {
	if got := anyQuestion("Which repo should turn blue: app or quotes? Both have code; config has none."); got != "Which repo should turn blue: app or quotes?" && got != "app or quotes?" {
		t.Errorf("got %q", got)
	}
	if got := anyQuestion("Done. It is blue."); got != "" {
		t.Errorf("no question: %q", got)
	}
}

// TestAnAnswerComesLaterWhenTheAskerRunsOut: an asker whose turn is about
// to run out does not wait for the agent it asked; it is told so, and the
// answer is posted once the asked agent is done.
func TestAnAnswerComesLaterWhenTheAskerRunsOut(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	poster := &fakePoster{}
	s.Poster = poster
	s.TurnTimeout = AnswerMargin // no time left to wait in
	_, content := chatIn(t, s, "chat-late", "homepage/lead", Message{Role: "user",
		Content: `call ask_agent {"agent":"homepage/tester","task":"Check the login page.","done_when":"It says whether it works.","mode":"answer"}`})
	if !strings.Contains(content, "homepage/tester is still working on it") || !strings.Contains(content, "its answer comes into this chat once it is done") {
		t.Fatalf("the asker was not told: %s", content)
	}
	var got []gateway.Post
	for i := 0; i < 100 && len(got) == 0; i++ {
		time.Sleep(50 * time.Millisecond)
		got = poster.all()
	}
	if len(got) != 1 || got[0].Agent != "homepage/tester" || !strings.Contains(got[0].Text, "which homepage/lead asked for alice, is done") || !strings.Contains(got[0].Text, "Task: Check the login page.") {
		t.Errorf("posted %+v", got)
	}
}

// TestALateAnswerWakesTheAsker: in a person's chat in the app the late
// answer is posted, and then begins a turn of the asker's with it, once the
// chat is free; the person is not made to have said anything. A turn so
// begun asks again only so often before the person speaks.
func TestALateAnswerWakesTheAsker(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	chats := &events.MemoryChats{}
	s.Chats = chats
	s.Poster = &AppPoster{Chats: chats, Domain: "example.com"}
	s.TurnTimeout = AnswerMargin
	defer func(d time.Duration) { wakeEvery = d }(wakeEvery)
	wakeEvery = 20 * time.Millisecond
	ctx := context.Background()
	alice := gateway.Person{Name: "alice"}
	ask := func(woken int) []events.ChatMessage {
		id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
		text := `call ask_agent {"agent":"homepage/tester","task":"Check the login page.","done_when":"It says whether it works.","mode":"answer"}`
		var from *handOver
		if woken > 0 {
			from = &handOver{Prompt: text, Run: sandbox.Run{StartedBy: "person", Chain: []string{"homepage/lead"}, Woken: woken}}
		}
		if _, _, err := s.startAppTurn(ctx, "tok-alice", alice, id, text, from); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		ms, _ := chats.ChatMessages(ctx, id)
		return ms
	}
	ms := ask(0)
	if len(ms) != 4 {
		t.Fatalf("want the person's message, the first answer, the tester's and the lead's again: %+v", ms)
	}
	people, posted := 0, false
	for _, m := range ms {
		if m.Role == events.ChatPerson {
			people++
		}
		posted = posted || strings.Contains(m.Text, "homepage/tester, which homepage/lead asked for alice, is done")
	}
	last := ms[len(ms)-1].Text
	if people != 1 || !posted || !strings.Contains(last, "This is Garrison, not alice") || !strings.Contains(last, "Task: Check the login page.") {
		t.Errorf("said by the person %d, posted %v, the woken turn: %s", people, posted, last)
	}
	if ms := ask(MaxWakes); len(ms) != 3 || !strings.Contains(ms[1].Text+ms[2].Text, "is still working on it") || strings.Contains(ms[1].Text+ms[2].Text, "This is Garrison") {
		t.Errorf("woken without end: %+v", ms)
	}
}

// A watcher whose first look found nothing has looked: after a restart, a
// failure that came while the service was down starts its routine once
// (review finding 07). A burst of more events than a page between two
// looks reaches it whole, its oldest too (finding 08).
func TestOnEventAfterARestartAndABurst(t *testing.T) {
	s, _, _ := setup(t)
	_, g := unitGit(t, "todo", []string{"alice"}, nil)
	feed := &events.Memory{}
	ctx := context.Background()
	s.Agents = fakeAgents{{Unit: "todo", Name: "operator", Prompt: "Op.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "failed-deploys", OnEvent: &agents.EventMatch{Kind: "deploy"}, Owner: "alice", Task: "Find out why it failed."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	store := &memState{}
	(&Routines{Server: s, Git: g, Feed: feed, Store: store, Now: time.Now}).Check(ctx) // first look: nothing
	feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Title: "deploy todo/web: while it was down"})
	r := &Routines{Server: s, Git: g, Feed: feed, Store: store, Now: time.Now} // restarted
	wait := func(n int) []gateway.Post {
		deadline := time.Now().Add(5 * time.Second)
		for len(poster.all()) < n && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		return poster.all()
	}
	r.Check(ctx)
	if posts := wait(1); len(posts) != 1 || !strings.Contains(posts[0].Text, "while it was down") {
		t.Fatalf("after a restart: %+v", posts)
	}
	r.Check(ctx)
	if posts := wait(2); len(posts) != 1 {
		t.Fatalf("ran twice on one event: %+v", posts)
	}

	for i := 1; i <= eventsSeen+11; i++ {
		feed.Record(ctx, events.Event{Kind: events.KindDeploy, Status: events.StatusFailed, Unit: "todo", Title: fmt.Sprintf("deploy todo/web: burst %d.", i)})
	}
	r.Check(ctx)
	posts := wait(2)
	if len(posts) != 2 || !strings.Contains(posts[1].Text, "burst 1.") || !strings.Contains(posts[1].Text, fmt.Sprintf("burst %d.", eventsSeen+11)) {
		t.Fatalf("a burst: %d posts, the last %.300q", len(posts), posts[len(posts)-1].Text)
	}
	r.Check(ctx)
	if posts := wait(3); len(posts) != 2 {
		t.Fatalf("a burst ran it again: %d posts", len(posts))
	}
}

// Two releases between two looks both reach an on_release routine, oldest
// first (review finding 08).
func TestOnReleaseTellsEveryReleaseSince(t *testing.T) {
	s, _, _ := setup(t)
	env, g := unitGit(t, "todo", []string{"alice"}, []string{"bob"}, "app")
	makeTag(t, env, "todo", "app", "v1")
	s.Agents = fakeAgents{{Unit: "todo", Name: "dev", Prompt: "Dev.", Tools: []string{"list_repos"}, Routines: []agents.Routine{
		{Name: "news", OnRelease: &agents.Release{Repo: "app"}, Owner: "bob", Task: "Write the news."},
	}}}
	withSandboxes(t, s)
	s.Gateway.ServiceKey = "k"
	poster := &fakePoster{}
	s.Poster = poster
	r := &Routines{Server: s, Git: g, Now: time.Now}
	r.Check(context.Background()) // first seen: v1
	for _, tag := range []string{"v2", "v3"} {
		time.Sleep(1100 * time.Millisecond)
		push(env, "todo", "app", map[string]string{"VERSION": tag + "\n"})
		makeTag(t, env, "todo", "app", tag)
	}
	r.Check(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(poster.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	posts := poster.all()
	if len(posts) != 1 || !strings.Contains(posts[0].Text, "todo/app released v2, v3") {
		t.Fatalf("two releases: %+v", posts)
	}
	r.Check(context.Background())
	time.Sleep(300 * time.Millisecond)
	if got := poster.all(); len(got) != 1 {
		t.Fatalf("ran again: %+v", got)
	}
}

// TestAnAskerWithALongTurnDoesNotWaitItOut: an asker with time left stops
// waiting after AskWait where the answer wakes it, so the person's chat is
// theirs again.
func TestAnAskerWithALongTurnDoesNotWaitItOut(t *testing.T) {
	s, _, _ := setup(t)
	withTeam(s)
	withSandboxes(t, s)
	chats := &events.MemoryChats{}
	s.Chats = chats
	s.Poster = &AppPoster{Chats: chats, Domain: "example.com"}
	s.TurnTimeout = time.Hour
	defer func(d, e time.Duration) { AskWait, wakeEvery = d, e }(AskWait, wakeEvery)
	AskWait, wakeEvery = 0, 20*time.Millisecond
	ctx := context.Background()
	id, _ := chats.MakeChat(ctx, events.Chat{Person: "alice", Agent: "homepage/lead"})
	text := `call ask_agent {"agent":"homepage/tester","task":"Check the login page.","done_when":"It says whether it works.","mode":"answer"}`
	if _, _, err := s.startAppTurn(ctx, "tok-alice", gateway.Person{Name: "alice"}, id, text, nil); err != nil {
		t.Fatal(err)
	}
	var all string
	for i := 0; i < 100 && !strings.Contains(all, "you wait no longer"); i++ {
		time.Sleep(50 * time.Millisecond)
		ms, _ := chats.ChatMessages(ctx, id)
		all = fmt.Sprintf("%+v", ms)
	}
	if !strings.Contains(all, "you wait no longer") {
		t.Errorf("the asker waited on: %s", all)
	}
}

// A chain is handed to the agent that leads it, and to no other; the lead
// asks the others for their steps.
func TestAChainGoesToItsLead(t *testing.T) {
	updates := agents.Chain{Name: "software-updates", Lead: "sentry"}
	commander := agents.Agent{Unit: "garrison", Name: "commander"}
	sentry := agents.Agent{Unit: "media", Name: "sentry", Chains: []agents.Chain{updates}}
	coder := agents.Agent{Unit: "media", Name: "coder", Chains: []agents.Chain{updates}}
	const task = "Run the chain software-updates for the unit media."
	for _, c := range []struct {
		what          string
		asker, target agents.Agent
		follows, task string
		refused       bool
	}{
		{"the coder in its place", commander, coder, "", task, true},
		{"the lead", commander, sentry, "", task, false},
		{"the lead asks for a step", sentry, coder, "", "For step 4 I run the chain software-updates: propose whoami v1.12.0.", false},
		{"within a chain", commander, coder, "software-updates", task, false},
		{"another task", commander, coder, "", "Change the colour.", false},
		{"a chain nobody knows", commander, coder, "", "Run the chain nothing.", false},
	} {
		why := notItsLead(c.asker, c.target, sandbox.Run{Follows: c.follows}, c.task)
		if (why != "") != c.refused || c.refused && !strings.Contains(why, "Ask sentry with this same task") {
			t.Errorf("%s: %q", c.what, why)
		}
	}
}
