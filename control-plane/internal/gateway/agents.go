package gateway

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/hooks"
)

// ToolNames are the tools an agent's agent.yaml may list. load_skill and
// read_skill_file come with skills and are not listed.
func ToolNames() []string {
	var out []string
	for _, s := range baseSpecs() {
		out = append(out, s.Name)
	}
	// The agent service's own, which an agent.yaml may name too.
	return append(out, AgentServiceTools...)
}

// AgentServiceTools are tools the agent service serves itself, not the
// gateway: generate_media, which needs the sandbox's media library,
// web_search, which asks the installation's SearXNG, and the agents'
// throwaway VMs (internal/vms).
var AgentServiceTools = []string{"generate_media", "generate_speech", "web_search", "vm_start", "vm_run", "vm_stop"}

// Catalog holds the agents as they work in every unit, as Run last read
// them, for the MCP endpoints to look up: a merged grant or routine counts
// from the next read. An agent it does not know yet, e.g. before the first
// read, is read from the Git server when it is asked for.
type Catalog struct {
	Git  *Git
	Wake <-chan struct{} // the Git server's events: read again at once

	mu       sync.RWMutex
	agents   map[string]agents.Agent // by ID
	problems map[string]bool         // logged already
}

// Run reads the agents of every unit now, then every interval or when
// woken, until ctx ends.
func (c *Catalog) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := c.Refresh(ctx); err != nil {
			log.Printf("agents: %v", err)
		}
		if !hooks.Sleep(ctx, interval, c.Wake) {
			return
		}
	}
}

// Refresh reads the agents of every unit, with their grants and routines
// on main, and logs what a unit's config leaves out, once.
func (c *Catalog) Refresh(ctx context.Context) error {
	units, err := c.Git.Units(ctx, "")
	if err != nil {
		return err
	}
	var list []agents.Agent
	seen := map[string]bool{}
	for _, u := range units {
		found, problems, err := c.Git.Agents(ctx, u.Name, "main")
		if err != nil {
			return fmt.Errorf("agents of %s: %w", u.Name, err)
		}
		for _, p := range problems {
			key := u.Name + "/config: " + p
			if !c.problems[key] {
				log.Printf("agents: left out: %s", key)
			}
			seen[key] = true
		}
		list = append(list, found...)
	}
	c.problems = seen
	c.Set(list)
	return nil
}

// Set replaces the catalog.
func (c *Catalog) Set(list []agents.Agent) {
	m := make(map[string]agents.Agent, len(list))
	for _, a := range list {
		m[a.ID()] = a
	}
	c.mu.Lock()
	c.agents = m
	c.mu.Unlock()
}

// Get looks an agent up by its instance, <unit>/<agent>.
func (c *Catalog) Get(id string) (agents.Agent, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	a, ok := c.agents[id]
	return a, ok
}

// Lookup is Get, reading the agent's unit from the Git server if it is unknown.
func (c *Catalog) Lookup(ctx context.Context, id string) (agents.Agent, bool) {
	if a, ok := c.Get(id); ok || c.Git == nil {
		return a, ok
	}
	ns, _, ok := strings.Cut(id, "/")
	if !ok || validOrg(ns) != nil {
		return agents.Agent{}, false
	}
	found, _, err := c.Git.Agents(ctx, ns, "main")
	if err != nil {
		log.Printf("agents of %s: %v", ns, err)
		return agents.Agent{}, false
	}
	c.mu.Lock()
	if c.agents == nil {
		c.agents = map[string]agents.Agent{}
	}
	var out agents.Agent
	ok = false
	for _, a := range found {
		c.agents[a.ID()] = a
		if a.ID() == id {
			out, ok = a, true
		}
	}
	c.mu.Unlock()
	return out, ok
}

// configFiles reads a unit's config repo at ref, as the admin.
type configFiles struct {
	g   *Git
	ns  string
	ref string
}

func (f configFiles) List(ctx context.Context, dir string) ([]agents.Entry, error) {
	file, err := f.g.Git.File(ctx, f.ns, ConfigRepo, dir, f.ref)
	if notFound(err) {
		return nil, agents.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	if file.Type != "dir" {
		return nil, agents.ErrNotExist // a file, not a directory
	}
	out := make([]agents.Entry, 0, len(file.Entries))
	for _, e := range file.Entries {
		out = append(out, agents.Entry{Name: e.Name, Type: e.Type})
	}
	return out, nil
}

func (f configFiles) Read(ctx context.Context, path string) (string, error) {
	data, err := f.g.Git.Read(ctx, f.ns, ConfigRepo, path, f.ref)
	if notFound(err) {
		return "", agents.ErrNotExist
	}
	return string(data), err
}

// Agents reads the agents as they work in a unit: garrison's agents,
// with the grants and routines of the unit's config repo at ref.
// garrison's agents are read at ref for garrison's own pull requests, which
// may change them, and on main for the others. A unit that does not
// exist has none.
func (g *Git) Agents(ctx context.Context, ns, ref string) ([]agents.Agent, []string, error) {
	if err := validOrg(ns); err != nil {
		return nil, nil, err
	}
	if _, err := g.Git.Unit(ctx, ns); notFound(err) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	platformRef := "main"
	if ns == PlatformUnit {
		platformRef = ref
	}
	return agents.Load(ctx, configFiles{g: g, ns: PlatformUnit, ref: platformRef}, configFiles{g: g, ns: ns, ref: ref}, ns, ToolNames())
}

// Definitions reads garrison's agents on main, as they work in garrison.
func (g *Git) Definitions(ctx context.Context) ([]agents.Agent, error) {
	defs, _, err := agents.Definitions(ctx, configFiles{g: g, ns: PlatformUnit, ref: "main"}, ToolNames())
	return defs, err
}

// AgentsWith is Agents on main with garrison's agents already read (defs),
// for going through every unit.
func (g *Git) AgentsWith(ctx context.Context, defs []agents.Agent, ns string) ([]agents.Agent, error) {
	if ns == PlatformUnit {
		list, _, err := g.Agents(ctx, ns, "main")
		return list, err
	}
	grants, routines, _, err := agents.Bindings(ctx, configFiles{g: g, ns: ns, ref: "main"}, defs)
	if err != nil {
		return nil, err
	}
	return agents.Bind(defs, ns, grants, routines), nil
}
