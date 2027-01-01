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
	// Network is the Docker network of the sandboxes, which this process is
	// on too: an internal one (test/evals.sh makes it).
	Network string
	Domain  string // home.test by default
	// Sampling, if set, is over every agent's own: to compare settings.
	Sampling agents.Sampling
}

// Turner runs one eval turn: agentapi.Server.EvalTurn, of the agent
// service in Garrison (the check garrison/evals) or of Local's.
type Turner interface {
	EvalTurn(ctx context.Context, e agentapi.EvalRun, person gateway.Person, history []agentapi.Message, say string) (agentapi.SaidInApp, error)
}

// Runner runs cases with a Turner, the agents read from files.
type Runner struct {
	turns Turner
	set   *agentSet
	base  agents.Sampling // over every agent's own
	close func()
}

// For is a Runner of the agents of files (garrison/config's), whose turns
// run with turns; sampling goes over every agent's own.
func For(turns Turner, files map[string]string, sampling agents.Sampling) *Runner {
	return &Runner{turns: turns, set: &agentSet{files: files, units: map[string][]agents.Agent{}}, base: sampling, close: func() {}}
}

// Local starts a Runner on this machine: the agent service in this
// process, its sandboxes on Docker; Close stops it.
func Local(ctx context.Context, cfg Config) (*Runner, error) {
	if cfg.Domain == "" {
		cfg.Domain = "home.test"
	}
	r := For(nil, cfg.Files, cfg.Sampling)
	if _, err := r.set.unit(ctx, agents.PlatformUnit); err != nil {
		return nil, err
	}
	// The sandboxes' bash is real, and an agent that looks for something
	// tries what it can reach. Their network leads nowhere but to this
	// process: not to the internet, this computer or its home network.
	here, err := ownAddress(ctx, cfg.Docker, cfg.Network)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(here, "0"))
	if err != nil {
		return nil, err
	}
	mgr := &sandbox.Manager{Engine: cfg.Docker, Image: cfg.Image, Network: cfg.Network, API: "http://" + ln.Addr().String(),
		Memory: 2 << 30, CPUs: 2, Pids: 1024, Ready: 2 * time.Minute, PerPerson: 4}
	s := &agentapi.Server{Agents: r.set, LLM: cfg.LLM, DefaultModel: cfg.Model, Domain: cfg.Domain, Sandboxes: mgr, MaxToolCalls: 40}
	srv := &http.Server{Handler: s.SandboxHandler()}
	go srv.Serve(ln)
	clean := func() {
		if err := mgr.Clean(context.Background()); err != nil {
			log.Printf("evals: %v", err)
		}
		if err := cfg.Docker.RemoveVolumes(context.Background(), sandbox.Label); err != nil {
			log.Printf("evals: %v", err)
		}
	}
	clean()
	r.turns = s
	r.close = func() { clean(); srv.Close() }
	return r, nil
}

// ownAddress is this process's address on network, which must be internal:
// one without a way out.
func ownAddress(ctx context.Context, d *sandbox.Docker, network string) (string, error) {
	internal, err := d.Internal(ctx, network)
	if err != nil {
		return "", fmt.Errorf("the sandboxes' network %q: %w", network, err)
	}
	if !internal {
		return "", fmt.Errorf("the sandboxes' network %q is not internal: the agents' commands would reach this computer's network", network)
	}
	subnets, err := d.Subnets(ctx, network)
	if err != nil {
		return "", err
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "", err
	}
	here := sandbox.OwnAddress(addrs, subnets)
	if here == "" {
		return "", fmt.Errorf("this process is not on the sandboxes' network %q", network)
	}
	return here, nil
}

// Close stops the Runner.
func (r *Runner) Close() { r.close() }

// Result is a case's runs.
type Result struct {
	Case   Case  `json:"case"`
	Runs   []Run `json:"runs"`
	Passed int   `json:"passed"`
}

// Rate is the share of its runs a result passed.
func (r Result) Rate() float64 { return float64(r.Passed) / float64(max(len(r.Runs), 1)) }

// Run runs c n times, one after the other; each in a new chat, in a new
// sandbox. Run i has seed i (from 1), unless the sampling sets one: on a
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
		run := r.once(ctx, c, seed)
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

func (r *Runner) once(ctx context.Context, c Case, seed int64) Run {
	a, ok, err := r.agent(ctx, c)
	if err != nil || !ok {
		why := fmt.Sprintf("no agent %s", c.Agent)
		if err != nil {
			why += ": " + err.Error()
		}
		return Run{Err: why, Misses: []string{why}}
	}
	f := &fake{files: r.set.files, agents: func(id string) (agents.Agent, bool) {
		a, ok, _ := r.set.Get(context.Background(), id)
		return a, ok
	}}
	f.start(c)
	var history []agentapi.Message
	for _, m := range c.History {
		if m.Person != "" {
			history = append(history, agentapi.Message{Role: "user", Content: m.Person})
		}
		if m.Agent != "" {
			history = append(history, agentapi.Message{Role: "assistant", Content: m.Agent})
		}
	}
	e := agentapi.EvalRun{Agent: a, UnitMD: c.UnitMD, Fake: f, Sampling: r.base.Over(agents.Sampling{Seed: &seed})}
	said, err := r.turns.EvalTurn(ctx, e, gateway.Person{Name: c.Person, Admin: c.Admin}, history, c.Say)
	run := Run{Calls: f.recorded(), Answer: said.Answer, Next: said.Next, Steps: said.Steps}
	if err != nil {
		run.Err = err.Error()
		run.Misses = []string{"the turn: " + err.Error()}
		return run
	}
	run.Misses = c.Expect.Check(run)
	return run
}

// agent is the agent c speaks to: in a unit's case, one named alone is
// the one working in the unit, else garrison's.
func (r *Runner) agent(ctx context.Context, c Case) (agents.Agent, bool, error) {
	if c.Unit != "" && !strings.Contains(c.Agent, "/") {
		if a, ok, err := r.set.Get(ctx, c.Unit+"/"+c.Agent); err != nil || ok {
			return a, ok, err
		}
	}
	return r.set.Get(ctx, AgentID(c.Agent))
}

// InUnit has the runner's agents in unit work by the unit's config files
// (grants.yaml, routines.yaml, autonomy.yaml), as a unit's cases run in
// the unit as it is, or as a pull request would have it.
func (r *Runner) InUnit(unit string, files map[string]string) *Runner {
	r.set.mu.Lock()
	defer r.set.mu.Unlock()
	if r.set.unitFiles == nil {
		r.set.unitFiles = map[string]map[string]string{}
	}
	r.set.unitFiles[unit] = files
	delete(r.set.units, unit)
	return r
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

// agentSet are garrison's agents, read from Files, as they work in each
// unit; only a unit given by InUnit gives them grants or routines.
type agentSet struct {
	files     map[string]string
	unitFiles map[string]map[string]string // a unit's config, by unit (InUnit)
	mu        sync.Mutex
	units     map[string][]agents.Agent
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
	} else if files, ok := s.unitFiles[unit]; ok {
		f = mapFiles(files)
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

// toolNames are every tool an agent may list, as the gateway knows them.
func toolNames() []string { return gateway.ToolNames() }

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
