package evals

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
	"garrison/control-plane/internal/sandbox"
)

// Config is what a Runner needs.
type Config struct {
	// Files are garrison/config's files: the agents, their prompts, skills
	// and cases (agents.PlatformFiles(), or a checkout's).
	Files  map[string]string
	LLM    *agentapi.LLM
	Model  string // the model every agent runs on here
	Docker *sandbox.Docker
	Image  string // the sandbox image
	Domain string // garrison.test by default
	// Sampling, if set, is over every agent's own: to compare settings.
	Sampling agents.Sampling
}

// Runner runs cases: the agent service with its sandboxes on Docker, the
// LLM, and the fake for every tool.
type Runner struct {
	base   agents.Sampling // the Config's
	server *agentapi.Server
	fake   *fake
	chats  *events.MemoryChats
	docker *sandbox.Docker
	http   *http.Server
}

// New starts a Runner; Close stops it.
func New(ctx context.Context, cfg Config) (*Runner, error) {
	if cfg.Domain == "" {
		cfg.Domain = "garrison.test"
	}
	set := &agentSet{files: cfg.Files, units: map[string][]agents.Agent{}}
	if _, err := set.unit(ctx, agents.PlatformUnit); err != nil {
		return nil, err
	}
	f := &fake{files: cfg.Files, agents: func(id string) (agents.Agent, bool) {
		a, ok, _ := set.Get(context.Background(), id)
		return a, ok
	}}
	// The sandboxes run on the host's network: they reach this process's
	// sandbox API on the loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	mgr := &sandbox.Manager{Engine: cfg.Docker, Image: cfg.Image, Network: "host", API: "http://" + ln.Addr().String(),
		Memory: 2 << 30, CPUs: 2, Pids: 1024, Ready: 2 * time.Minute, PerPerson: 4}
	chats := &events.MemoryChats{}
	s := &agentapi.Server{Agents: set, LLM: cfg.LLM, DefaultModel: cfg.Model, Domain: cfg.Domain, Sandboxes: mgr,
		Chats: chats, Units: units{f}, Fake: f, MaxToolCalls: 40, Sampling: cfg.Sampling}
	r := &Runner{base: cfg.Sampling, server: s, fake: f, chats: chats, docker: cfg.Docker, http: &http.Server{Handler: s.SandboxHandler()}}
	go r.http.Serve(ln)
	r.clean(ctx)
	return r, nil
}

// Close stops the Runner and removes its sandboxes.
func (r *Runner) Close() {
	r.clean(context.Background())
	r.http.Close()
}

// clean removes the sandboxes and their volumes: every run starts afresh.
func (r *Runner) clean(ctx context.Context) {
	if err := r.server.Sandboxes.Clean(ctx); err != nil {
		log.Printf("evals: %v", err)
	}
	if err := r.docker.RemoveVolumes(ctx, sandbox.Label); err != nil {
		log.Printf("evals: %v", err)
	}
}

// Result is a case's runs.
type Result struct {
	Case   Case  `json:"case"`
	Runs   []Run `json:"runs"`
	Passed int   `json:"passed"`
}

// Run runs c n times, one after the other; each in a new chat, in a new
// sandbox. Run i has seed i (from 1), unless the Config sets one: on a
// model server that takes seeds, the runs differ from one another, as an
// LLM's answers do, but the same run of the same prompt is the same again,
// so a comparison of two prompts compares like with like, and a failed
// run is seen again with -seed. done, if set, hears of each run as it ends.
func (r *Runner) Run(ctx context.Context, c Case, n int, done func(Run)) Result {
	res := Result{Case: c}
	for i := 0; i < n; i++ {
		seed := int64(i + 1)
		if r.base.Seed != nil {
			seed = *r.base.Seed
		}
		r.server.Sampling = r.base.Over(agents.Sampling{Seed: &seed})
		run := r.once(ctx, c)
		run.Seed = seed
		if len(run.Misses) == 0 {
			res.Passed++
		}
		res.Runs = append(res.Runs, run)
		if done != nil {
			done(run)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return res
}

func (r *Runner) once(ctx context.Context, c Case) Run {
	defer r.clean(ctx)
	r.fake.start(c)
	id := AgentID(c.Agent)
	chat, err := r.chats.MakeChat(ctx, events.Chat{Person: c.Person, Agent: id, Title: c.Name})
	if err != nil {
		return Run{Err: err.Error(), Misses: []string{"the chat: " + err.Error()}}
	}
	for _, m := range c.History {
		if m.Person != "" {
			r.chats.AddChatMessage(ctx, events.ChatMessage{Chat: chat, Role: events.ChatPerson, Text: m.Person})
		}
		if m.Agent != "" {
			r.chats.AddChatMessage(ctx, events.ChatMessage{Chat: chat, Role: events.ChatAgent, Text: m.Agent})
		}
	}
	said, err := r.server.SayInApp(ctx, gateway.Person{Name: c.Person, Admin: c.Admin}, "eval", chat, c.Say)
	run := Run{Calls: r.fake.recorded(), Answer: said.Answer, Next: said.Next, Steps: said.Steps}
	if err != nil {
		run.Err = err.Error()
		run.Misses = []string{"the turn: " + err.Error()}
		return run
	}
	run.Misses = c.Expect.Check(run)
	return run
}

// AgentID is the agent a case names: garrison's by its name alone.
func AgentID(name string) string {
	if strings.Contains(name, "/") {
		return name
	}
	return agents.PlatformUnit + "/" + name
}

// Cases are the cases in files (agents/<name>/evals.yaml), of agent only
// if it is set, sorted by agent and file order.
func Cases(files map[string]string, agent string) ([]Case, error) {
	var paths []string
	for p := range files {
		if path.Base(p) == File && strings.HasPrefix(p, agents.Dir+"/") && strings.Count(p, "/") == 2 {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var out []Case
	for _, p := range paths {
		name := path.Base(path.Dir(p))
		cases, err := Parse([]byte(files[p]), name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		for _, c := range cases {
			if agent == "" || agent == name || agent == c.Agent || AgentID(agent) == AgentID(c.Agent) {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// units tell the agent about the unit: the running case's unit.md.
type units struct{ f *fake }

func (u units) UnitMD(context.Context, string, string) (string, error) { return u.md(), nil }
func (u units) PersonUnitsMD(context.Context, string) (string, error)  { return u.md(), nil }
func (u units) md() string {
	u.f.mu.Lock()
	defer u.f.mu.Unlock()
	return u.f.c.UnitMD
}

// agentSet are garrison's agents, read from Files, as they work in each
// unit; no unit gives them grants or routines here.
type agentSet struct {
	files map[string]string
	mu    sync.Mutex
	units map[string][]agents.Agent
}

func (s *agentSet) unit(ctx context.Context, unit string) ([]agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if list, ok := s.units[unit]; ok {
		return list, nil
	}
	platform := mapFiles(s.files)
	var f agents.Files = mapFiles{}
	if unit == agents.PlatformUnit {
		f = platform
	}
	list, problems, err := agents.Load(ctx, platform, f, unit, toolNames())
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no agents: %s", strings.Join(problems, "; "))
	}
	for _, p := range problems {
		log.Printf("evals: %s", p)
	}
	s.units[unit] = list
	return list, nil
}

func (s *agentSet) All(ctx context.Context) ([]agents.Agent, error) {
	return s.unit(ctx, agents.PlatformUnit)
}

func (s *agentSet) Get(ctx context.Context, id string) (agents.Agent, bool, error) {
	unit, name, ok := strings.Cut(id, "/")
	if !ok {
		return agents.Agent{}, false, nil
	}
	list, err := s.unit(ctx, unit)
	if err != nil {
		return agents.Agent{}, false, err
	}
	for _, a := range list {
		if a.Name == name {
			return a, true, nil
		}
	}
	return agents.Agent{}, false, nil
}

// toolNames are every tool an agent may list: the gateway's and the agent
// service's own.
func toolNames() []string {
	var out []string
	for _, sp := range gateway.SpecsFor(nil) {
		out = append(out, sp.Name)
	}
	return append(out, "merge_change", "propose_skill", "propose_chain",
		agentapi.WebSearch, agentapi.GenerateMedia, agentapi.GenerateSpeech)
}

// mapFiles are a config repo's files by path (agents.Files).
type mapFiles map[string]string

func (m mapFiles) List(_ context.Context, dir string) ([]agents.Entry, error) {
	seen := map[string]string{}
	prefix := strings.TrimSuffix(dir, "/") + "/"
	if dir == "" {
		prefix = ""
	}
	for p := range m {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if first, _, deeper := strings.Cut(rest, "/"); deeper {
			seen[first] = "dir"
		} else {
			seen[rest] = "file"
		}
	}
	if len(seen) == 0 {
		return nil, agents.ErrNotExist
	}
	var out []agents.Entry
	for name, typ := range seen {
		out = append(out, agents.Entry{Name: name, Type: typ})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m mapFiles) Read(_ context.Context, p string) (string, error) {
	if s, ok := m[p]; ok {
		return s, nil
	}
	return "", agents.ErrNotExist
}
