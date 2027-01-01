// Package agents reads the agents. They are all defined in garrison's
// config repo: one folder per agent under agents/, with agent.yaml (model,
// tools, skills) and prompt.md, and skills shared by them under skills/.
// Skills use the Agent Skills format: a folder with SKILL.md.
//
// Each agent works in every unit: in a unit it is an instance,
// <unit>/<agent>, with the rights (grants.yaml) and routines
// (routines.yaml) that unit's config repo gives it.
package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/blueprints"
	"garrison/templates"

	"gopkg.in/yaml.v3"
)

const (
	Dir        = "agents" // in the config repo: one folder per agent
	SkillsDir  = "skills" // shared skills; also an agent's own, inside its folder
	ConfigFile = "agent.yaml"
	PromptFile = "prompt.md"
	// SoulFile is an agent's character: how it speaks and goes about its
	// work, apart from what it does (prompt.md). Optional.
	SoulFile = "soul.md"
	// CultureFile, at the top of garrison/config, is what every agent
	// shares: the crew's values, before each one's character. Optional.
	CultureFile = "culture.md"
	// ConventionsFile, beside it, is how things are done in Garrison
	// unless a person wants otherwise (docs/blueprints.md): every agent has
	// it in its prompt, so it is a page at most. Optional.
	ConventionsFile = "conventions.md"
	SkillFile       = "SKILL.md"
	// OperatorName is the agent garrison has unless its config repo says
	// otherwise.
	OperatorName = "operator"
	// GrantsFile and RoutinesFile, in a unit's config repo, give
	// garrison's agents rights and routines there.
	GrantsFile   = "grants.yaml"
	RoutinesFile = "routines.yaml"
	// CommanderName is the agent of garrison that finds the agent for a task.
	CommanderName = "commander"
	// PlatformUnit is the platform's own unit.
	PlatformUnit = "garrison"
	// ControlPlaneRepo is the platform's repo the deployer itself runs from.
	ControlPlaneRepo = "control-plane"
	// AnyAgent, as agents: any, lets an agent ask every agent the person may
	// use. Only garrison's agents, which root admins approve, may.
	AnyAgent  = "any"
	maxPrompt = 32000
	maxSoul   = 4000
)

// Agent is one of garrison's agents, working in a unit: its instance
// there.
type Agent struct {
	Unit        string // where it works: its rights, routines and channel
	Name        string
	Description string
	Model       string   // empty: the platform's default
	Tools       []string // gateway tools it may use
	Prompt      string   // prompt.md
	Soul        string   // soul.md: its character; empty for none
	Culture     string   // culture.md of garrison/config: what all agents share
	Conventions string   // conventions.md there: how things are done
	Areas       string   // blueprints/areas.yaml there, a line each: the areas of people's wishes
	// Public: what it writes speaks for the unit in public (a website's
	// news, release notes, announcements), so a person always merges it,
	// even where the unit's agents decide; it has no merge_change.
	Public bool
	// Wide: it serves all of Garrison, not one unit (the commander, the
	// operator): the app offers a chat with it beside every page, and not
	// on a unit's page, where the unit's specialists are.
	Wide     bool
	Skills   []Skill  // shared ones it names, then its own
	Visible  string   // members: only the unit's people; empty: as its repos (WorksOn)
	Asks     []string // agents it may ask for work, by name
	Grants   []Grant  // rights of its own in Unit (grants.yaml)
	Routines []Routine
	Internet Internet // what its sandbox reaches through the proxy
	Chains   []Chain  // the chains of command it is part of; every one for the commander
	// Turn is how long one of its turns may take; 0: the agent service's
	// default (10 minutes). For agents whose work takes long, e.g. designer,
	// whose videos take minutes each.
	Turn time.Duration
	// Memory is its sandbox's memory in bytes; 0: the agent service's
	// default (1 GiB). For agents whose tools need more, e.g. designer's ffmpeg.
	Memory int64
	// Packages are Alpine packages its sandbox has from the start: they are
	// built into an image of its own (agentapi.Images).
	Packages []string
	// Sampling is how its LLM picks each next token, where agent.yaml says
	// (sampling: temperature, top_p, top_k, min_p, seed); the rest is the
	// model server's default.
	Sampling Sampling
}

// Sampling are the settings of an LLM request that say how the next token
// is picked; nil: the model server's default. Lower temperature and top_p
// make an agent decide alike from one run to the next; a seed, on servers
// that take one, the same. top_k and min_p are not OpenAI's own: llama.cpp,
// vLLM and Ollama take them, other providers may refuse the request.
type Sampling struct {
	Temperature *float64 `yaml:"temperature,omitempty" json:"temperature,omitempty"`
	TopP        *float64 `yaml:"top_p,omitempty" json:"top_p,omitempty"`
	TopK        *int     `yaml:"top_k,omitempty" json:"top_k,omitempty"`
	MinP        *float64 `yaml:"min_p,omitempty" json:"min_p,omitempty"`
	Seed        *int64   `yaml:"seed,omitempty" json:"seed,omitempty"`
}

// Check says what is out of range.
func (s Sampling) Check() []string {
	var why []string
	if t := s.Temperature; t != nil && (*t < 0 || *t > 2) {
		why = append(why, fmt.Sprintf("sampling: temperature %g: from 0 to 2", *t))
	}
	if p := s.TopP; p != nil && (*p <= 0 || *p > 1) {
		why = append(why, fmt.Sprintf("sampling: top_p %g: above 0, at most 1", *p))
	}
	if k := s.TopK; k != nil && (*k < 1 || *k > 1000) {
		why = append(why, fmt.Sprintf("sampling: top_k %d: from 1 to 1000", *k))
	}
	if p := s.MinP; p != nil && (*p < 0 || *p > 1) {
		why = append(why, fmt.Sprintf("sampling: min_p %g: from 0 to 1", *p))
	}
	return why
}

// Over is s with what o sets instead.
func (s Sampling) Over(o Sampling) Sampling {
	if o.Temperature != nil {
		s.Temperature = o.Temperature
	}
	if o.TopP != nil {
		s.TopP = o.TopP
	}
	if o.TopK != nil {
		s.TopK = o.TopK
	}
	if o.MinP != nil {
		s.MinP = o.MinP
	}
	if o.Seed != nil {
		s.Seed = o.Seed
	}
	return s
}

// Fields are s as fields of an OpenAI-style chat request, only those set.
func (s Sampling) Fields() map[string]any {
	out := map[string]any{}
	if s.Temperature != nil {
		out["temperature"] = *s.Temperature
	}
	if s.TopP != nil {
		out["top_p"] = *s.TopP
	}
	if s.TopK != nil {
		out["top_k"] = *s.TopK
	}
	if s.MinP != nil {
		out["min_p"] = *s.MinP
	}
	if s.Seed != nil {
		out["seed"] = *s.Seed
	}
	return out
}

// MaxMemory is the most memory an agent.yaml may give its sandbox: the
// most the admission policy garrison-sandboxes lets a sandbox have
// (garrison/platform/kubernetes.yaml).
const MaxMemory = 4 << 30

// MaxTurn is the longest turn an agent.yaml may give its agent: agents may
// work for hours (a short, a long build or research), a day at most, so a
// turn that never ends still ends.
const MaxTurn = 24 * time.Hour

// ID is the instance: <unit>/<agent>. Garrison's, garrison/<agent>, is
// the model id in the chat.
func (a Agent) ID() string { return a.Unit + "/" + a.Name }

// DisplayName is what people see and type after @ in the chat: the agent's
// name. It is the same agent in every channel, working in the channel's
// unit.
func (a Agent) DisplayName() string { return a.Name }

// NameOf is the agent's name in an ID or a name: operator for
// lab/operator, garrison/operator or operator.
func NameOf(id string) string {
	_, name, ok := strings.Cut(id, "/")
	if !ok {
		return id
	}
	return name
}

// AsksAny tells whether a may ask every agent the person may use.
func (a Agent) AsksAny() bool { return slices.Contains(a.Asks, AnyAgent) }

// MayAsk tells whether a may hand work to the agent id (an instance or a
// name): one of its agents, or any but itself with agents: any. Whether the
// person may use it is the agent service's to check.
func (a Agent) MayAsk(id string) bool {
	name := NameOf(id)
	return name != a.Name && (a.AsksAny() || slices.ContainsFunc(a.Asks, func(x string) bool { return NameOf(x) == name }))
}

// Skill is a skill an agent may load.
type Skill struct {
	Name        string
	Description string
	Dir         string // its folder in the config repo
}

// Entry is one entry of a directory listing.
type Entry struct {
	Name string
	Type string // "file" or "dir"
}

// Files reads the config repo at one commit.
type Files interface {
	// List lists a directory; ErrNotExist if there is none.
	List(ctx context.Context, dir string) ([]Entry, error)
	// Read reads a file; ErrNotExist if there is none.
	Read(ctx context.Context, path string) (string, error)
}

var ErrNotExist = errors.New("does not exist")

var (
	agentName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)
)

// packageName is an Alpine package, without a version or a repository: the
// name goes into the command that installs it.
var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+._-]{0,63}$`)

const maxPackages = 40

type config struct {
	Description string   `yaml:"description"`
	Model       string   `yaml:"model"`
	Tools       toolList `yaml:"tools"`
	Skills      []string `yaml:"skills"`
	Visible     string   `yaml:"visible,omitempty"` // only "members"
	Agents      askList  `yaml:"agents,omitempty"`
	Internet    Internet `yaml:"internet,omitempty"`
	Enabled     *bool    `yaml:"enabled,omitempty"`
	Turn        string   `yaml:"turn,omitempty"`     // e.g. 2h: how long a turn may take, at most MaxTurn (a day)
	Memory      string   `yaml:"memory,omitempty"`   // e.g. 4Gi: its sandbox's memory, 256Mi to MaxMemory
	Packages    []string `yaml:"packages,omitempty"` // Alpine packages in its sandbox's image, e.g. [postgresql18-client, python3]
	Sampling    Sampling `yaml:"sampling,omitempty"` // how its LLM picks tokens: temperature, top_p, top_k, min_p, seed
	Public      bool     `yaml:"public,omitempty"`   // it speaks for units in public: a person merges what it writes
	Wide        bool     `yaml:"wide,omitempty"`     // it serves all of Garrison: the app offers it beside every page, not in a unit
	// Not here any more: each unit gives the agent these in its own
	// config repo, or none.
	Repos    any `yaml:"repos,omitempty"`
	Grants   any `yaml:"grants,omitempty"`
	Routines any `yaml:"routines,omitempty"`
}

// AllTools, as tools: all, gives an agent every tool, also those added
// later.
const AllTools = "all"

// toolList is tools in agent.yaml: a list of tools, or all.
type toolList []string

func (l *toolList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Value == AllTools {
		*l = toolList{AllTools}
		return nil
	}
	var names []string
	if err := n.Decode(&names); err != nil {
		return err
	}
	*l = names
	return nil
}

// askList is agents in agent.yaml: a list of agents, or any.
type askList []string

func (l *askList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = askList{n.Value}
		return nil
	}
	var ids []string
	if err := n.Decode(&ids); err != nil {
		return err
	}
	*l = ids
	return nil
}

func (l askList) MarshalYAML() (any, error) {
	if len(l) == 1 && l[0] == AnyAgent {
		return AnyAgent, nil
	}
	return []string(l), nil
}

// Load reads the agents as they work in unit: garrison's agents, from
// platform (garrison's config repo), with the grants and routines of f
// (unit's config repo; platform itself for garrison). tools are the
// names agents may list. Problems name what is wrong with each agent, skill,
// grant or routine that is left out; garrison's own problems only for
// garrison. err is for failing to read at all.
func Load(ctx context.Context, platform, f Files, unit string, tools []string) ([]Agent, []string, error) {
	defs, problems, err := Definitions(ctx, platform, tools)
	if err != nil {
		return nil, nil, err
	}
	if unit != PlatformUnit {
		problems = nil // garrison's to fix, in its own pull requests
		if _, err := f.List(ctx, Dir); err == nil {
			problems = append(problems, Dir+"/: agents are defined in garrison/config only, and work in every unit; remove this folder, and give them rights and routines here in "+GrantsFile+" and "+RoutinesFile)
		} else if !errors.Is(err, ErrNotExist) {
			return nil, nil, err
		}
	}
	grants, routines, more, err := Bindings(ctx, f, defs)
	if err != nil {
		return nil, nil, err
	}
	return Bind(defs, unit, grants, routines), append(problems, more...), nil
}

// Bind makes the instances of garrison's agents in unit, each with its
// grants and routines there.
func Bind(defs []Agent, unit string, grants map[string][]Grant, routines map[string][]Routine) []Agent {
	out := make([]Agent, 0, len(defs))
	for _, d := range defs {
		d.Unit = unit
		d.Grants = grants[d.Name]
		d.Routines = routines[d.Name]
		out = append(out, d)
	}
	return out
}

// Bindings reads a unit's grants.yaml and routines.yaml: lists, each
// entry naming one of garrison's agents (defs) with agent. Entries that are
// wrong are left out, and named in problems.
func Bindings(ctx context.Context, f Files, defs []Agent) (map[string][]Grant, map[string][]Routine, []string, error) {
	known := func(name string) string {
		switch {
		case name == "":
			return "agent is missing: which of garrison's agents it is for"
		case !slices.ContainsFunc(defs, func(a Agent) bool { return a.Name == name }):
			var names []string
			for _, a := range defs {
				names = append(names, a.Name)
			}
			return fmt.Sprintf("there is no agent %q in garrison; the agents are: %s", name, strings.Join(names, ", "))
		}
		return ""
	}
	var problems []string
	grants := map[string][]Grant{}
	var gs []Grant
	if raw, err := f.Read(ctx, GrantsFile); err == nil {
		if err := decodeStrict(raw, &gs); err != nil {
			problems = append(problems, GrantsFile+": "+err.Error())
			gs = nil
		}
	} else if !errors.Is(err, ErrNotExist) {
		return nil, nil, nil, err
	}
	for i, g := range gs {
		at := fmt.Sprintf("%s: [%d]", GrantsFile, i)
		g.Agent = NameOf(g.Agent)
		if why := known(g.Agent); why != "" {
			problems = append(problems, at+": "+why)
			continue
		}
		ok, why := checkGrants([]Grant{g})
		if len(why) > 0 {
			for _, w := range why {
				problems = append(problems, at+" "+strings.TrimPrefix(w, "grants[0]: "))
			}
			continue
		}
		grants[g.Agent] = append(grants[g.Agent], ok...)
	}
	routines := map[string][]Routine{}
	var rs []Routine
	if raw, err := f.Read(ctx, RoutinesFile); err == nil {
		if err := decodeStrict(raw, &rs); err != nil {
			problems = append(problems, RoutinesFile+": "+err.Error())
			rs = nil
		}
	} else if !errors.Is(err, ErrNotExist) {
		return nil, nil, nil, err
	}
	// The routines the unit's repos ask for in their upkeep.yaml, checked
	// with its own; each may propose into its repo with nobody watching.
	upkeep, upkeepRepo, why, err := unitUpkeep(ctx, f)
	if err != nil {
		return nil, nil, nil, err
	}
	problems = append(problems, why...)
	type entry struct {
		at string
		r  Routine
	}
	var all []entry
	for i, r := range rs {
		all = append(all, entry{fmt.Sprintf("%s: [%d]", RoutinesFile, i), r})
	}
	for _, r := range upkeep {
		all = append(all, entry{upkeepRepo[r.Name] + "/" + RepoUpkeepFile + ": " + strings.TrimPrefix(r.Name, "upkeep-"+upkeepRepo[r.Name]+"-"), r})
	}
	seen := map[string]bool{}
	for _, en := range all {
		at, r := en.at, en.r
		r.Agent = NameOf(r.Agent)
		if r.Chain != "" {
			c, ok := ChainNamed(defs, r.Chain)
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: there is no chain %q in garrison's %s/", at, r.Chain, ChainsDir))
				continue
			case r.Agent == "":
				r.Agent = c.Lead
			case r.Agent != c.Lead:
				problems = append(problems, fmt.Sprintf("%s: the chain %s is run by its lead, %s, not %s; leave agent out", at, c.Name, c.Lead, r.Agent))
				continue
			}
			r.Task = strings.Join(slices.DeleteFunc([]string{"Run the chain " + c.Name + ".", c.Conditions(), strings.TrimSpace(r.Task)}, func(s string) bool { return s == "" }), " ")
		}
		if why := known(r.Agent); why != "" {
			problems = append(problems, at+": "+why)
			continue
		}
		ok, why := checkRoutines([]Routine{r})
		if seen[r.Agent+"/"+r.Name] {
			why = append(why, fmt.Sprintf("there are two routines %q of %s", r.Name, r.Agent))
		}
		seen[r.Agent+"/"+r.Name] = true
		if len(why) > 0 {
			for _, w := range why {
				problems = append(problems, at+" "+strings.TrimPrefix(w, "routines[0]: "))
			}
			continue
		}
		routines[r.Agent] = append(routines[r.Agent], ok...)
		if repo := upkeepRepo[r.Name]; repo != "" && !slices.ContainsFunc(grants[r.Agent], func(g Grant) bool { return g.Repo == repo && g.Unattended }) {
			grants[r.Agent] = append(grants[r.Agent], Grant{Agent: r.Agent, Repo: repo, Level: LevelPropose, For: ForMembers, Unattended: true})
			// A system stack whose repo lets its updates merge by themselves:
			// garrison has no autonomy.yaml, so the right is this one, for
			// versions alone. Never the control plane: it is what goes back
			// when an update fails.
			if rf, ok := f.(RepoFiles); ok && rf.Unit() == PlatformUnit && r.Chain == UpdatesChain && r.Merge == MergeAuto && repo != ControlPlaneRepo {
				grants[r.Agent] = append(grants[r.Agent], Grant{Agent: r.Agent, Repo: repo, Branch: "main", Level: LevelAutonomous, For: ForAdmins, Unattended: true, Images: true})
			}
		}
	}
	// What the unit publishes to others is checked with the rest, though
	// only other units' routines read it (Git.Publishes).
	if raw, err := f.Read(ctx, PublishesFile); err == nil {
		_, why := ParsePublishes([]byte(raw))
		problems = append(problems, why...)
	} else if !errors.Is(err, ErrNotExist) {
		return nil, nil, nil, err
	}
	return grants, routines, problems, nil
}

func decodeStrict(raw string, out any) error {
	dec := yaml.NewDecoder(strings.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// Definitions reads garrison's agents from its config repo (f), as they
// are defined, working in garrison. Without an agents folder, garrison has
// the operator, with every tool.
func Definitions(ctx context.Context, f Files, tools []string) (out []Agent, problems []string, err error) {
	unit := PlatformUnit
	culture, cproblem, err := readShared(ctx, f, CultureFile, "the values all agents share are a few lines")
	if err != nil {
		return nil, nil, err
	}
	conventions, vproblem, err := readShared(ctx, f, ConventionsFile, "every agent reads it in every turn, so it is a page at most; what is particular to one kind of wish goes in a blueprint")
	if err != nil {
		return nil, nil, err
	}
	areas, aproblem, err := readAreas(ctx, f)
	if err != nil {
		return nil, nil, err
	}
	entries, err := f.List(ctx, Dir)
	if errors.Is(err, ErrNotExist) {
		return []Agent{Operator(unit, tools)}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	shared, problems, err := loadSkills(ctx, f, SkillsDir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if e.Type != "dir" {
			continue // e.g. a README
		}
		a, why, err := load(ctx, f, unit, e.Name, tools, shared)
		if err != nil {
			return nil, nil, err
		}
		if len(why) > 0 {
			for _, w := range why {
				problems = append(problems, Dir+"/"+e.Name+": "+w)
			}
			continue
		}
		if a.Name == "" {
			continue // enabled: false
		}
		out = append(out, a)
	}
	// The agents one asks must be there.
	var kept []Agent
	for _, a := range out {
		var why []string
		for _, name := range a.Asks {
			if name != AnyAgent && !slices.ContainsFunc(out, func(b Agent) bool { return b.Name == name }) {
				why = append(why, fmt.Sprintf("agents: there is no agent %s", name))
			}
		}
		if len(why) > 0 {
			for _, w := range why {
				problems = append(problems, Dir+"/"+a.Name+": "+w)
			}
			continue
		}
		kept = append(kept, a)
	}
	chains, why, err := LoadChains(ctx, f, kept)
	if err != nil {
		return nil, nil, err
	}
	bindChains(kept, chains)
	for i := range kept {
		kept[i].Culture, kept[i].Conventions, kept[i].Areas = culture, conventions, areas
	}
	for _, p := range []string{cproblem, vproblem, aproblem} {
		if p != "" {
			problems = append(problems, p)
		}
	}
	return kept, append(problems, why...), nil
}

// readAreas reads the areas of the blueprints, as a prompt lists them.
func readAreas(ctx context.Context, f Files) (lines, problem string, err error) {
	raw, err := f.Read(ctx, blueprints.AreasFile)
	if errors.Is(err, ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	areas, err := blueprints.ParseAreas([]byte(raw))
	if err != nil {
		return "", blueprints.AreasFile + ": " + err.Error(), nil
	}
	return blueprints.AreaLines(areas), "", nil
}

// readShared reads a file of garrison/config that every agent has in its
// prompt: "" without one; one too long is left out, with the problem and why.
func readShared(ctx context.Context, f Files, file, why string) (text, problem string, err error) {
	s, err := f.Read(ctx, file)
	switch {
	case errors.Is(err, ErrNotExist):
		return "", "", nil
	case err != nil:
		return "", "", err
	case len(s) > maxSoul:
		return "", fmt.Sprintf("%s is longer than %d bytes: %s", file, maxSoul, why), nil
	}
	return strings.TrimSpace(s), "", nil
}

func load(ctx context.Context, f Files, unit, name string, tools []string, shared map[string]Skill) (Agent, []string, error) {
	var why []string
	if !agentName.MatchString(name) || len(name) > 40 {
		return Agent{}, []string{"the folder name must be lowercase letters, digits and dashes, at most 40"}, nil
	}
	dir := Dir + "/" + name
	raw, err := f.Read(ctx, dir+"/"+ConfigFile)
	if errors.Is(err, ErrNotExist) {
		return Agent{}, []string{ConfigFile + " is missing"}, nil
	} else if err != nil {
		return Agent{}, nil, err
	}
	var c config
	if err := decodeStrict(raw, &c); err != nil {
		return Agent{}, []string{ConfigFile + ": " + err.Error()}, nil
	}
	for field, n := range map[string]any{"repos": c.Repos, "grants": c.Grants, "routines": c.Routines} {
		if n != nil {
			where := map[string]string{"repos": "it clones what it needs", "grants": "each unit gives them in " + GrantsFile + " of its config repo", "routines": "each unit gives them in " + RoutinesFile + " of its config repo"}[field]
			why = append(why, fmt.Sprintf("%s: %s is not part of an agent: %s", ConfigFile, field, where))
		}
	}
	prompt, err := f.Read(ctx, dir+"/"+PromptFile)
	switch {
	case errors.Is(err, ErrNotExist):
		why = append(why, PromptFile+" is missing")
	case err != nil:
		return Agent{}, nil, err
	case strings.TrimSpace(prompt) == "":
		why = append(why, PromptFile+" is empty")
	case len(prompt) > maxPrompt:
		why = append(why, fmt.Sprintf("%s is longer than %d bytes", PromptFile, maxPrompt))
	}
	soul, err := f.Read(ctx, dir+"/"+SoulFile)
	switch {
	case errors.Is(err, ErrNotExist):
		soul = "" // a character is optional
	case err != nil:
		return Agent{}, nil, err
	case len(soul) > maxSoul:
		why = append(why, fmt.Sprintf("%s is longer than %d bytes: a character is a few lines; what the agent does goes in %s", SoulFile, maxSoul, PromptFile))
	}
	if len(c.Description) > 300 {
		why = append(why, "description is longer than 300 characters")
	}
	if c.Model != "" && !modelName.MatchString(c.Model) {
		why = append(why, fmt.Sprintf("model %q is not a model name", c.Model))
	}
	if len(c.Tools) == 1 && c.Tools[0] == AllTools {
		c.Tools = slices.Clone(tools)
	}
	if c.Public && slices.Contains(c.Tools, "merge_change") {
		why = append(why, "public: true and merge_change: what an agent writes for the public is merged by a person, never by an agent; leave merge_change out")
	}
	seen := map[string]bool{}
	for _, t := range c.Tools {
		switch {
		case !slices.Contains(tools, t):
			why = append(why, fmt.Sprintf("there is no tool %q; the tools are: %s", t, strings.Join(tools, ", ")))
		case seen[t]:
			why = append(why, fmt.Sprintf("tool %q is listed twice", t))
		}
		seen[t] = true
	}
	if c.Visible != "" && c.Visible != VisibleMembers {
		why = append(why, fmt.Sprintf("visible can only be members, to keep the agent to the unit's people; without it the agent follows its repos: for everyone, unless one is private. Not %q", c.Visible))
	}
	asks, w := checkAsks(name, c.Agents)
	why = append(why, w...)
	var skills []Skill
	for _, s := range c.Skills {
		sk, ok := shared[s]
		if !ok {
			why = append(why, fmt.Sprintf("there is no shared skill %q in %s/", s, SkillsDir))
			continue
		}
		if !slices.ContainsFunc(skills, func(x Skill) bool { return x.Name == s }) {
			skills = append(skills, sk)
		}
	}
	own, problems, err := loadSkills(ctx, f, dir+"/"+SkillsDir)
	if err != nil {
		return Agent{}, nil, err
	}
	why = append(why, problems...)
	for _, name := range sortedKeys(own) {
		if slices.ContainsFunc(skills, func(x Skill) bool { return x.Name == name }) {
			why = append(why, fmt.Sprintf("skill %q is both shared and its own", name))
			continue
		}
		skills = append(skills, own[name])
	}
	var turn time.Duration
	if c.Turn != "" {
		d, err := time.ParseDuration(c.Turn)
		if err != nil || d < time.Minute || d > MaxTurn {
			why = append(why, fmt.Sprintf("turn %q: a duration from 1m to %s, e.g. 2h", c.Turn, MaxTurn))
		}
		turn = d
	}
	var memory int64
	if c.Memory != "" {
		memory = parseMemory(c.Memory)
		if memory < 256<<20 || memory > MaxMemory {
			why = append(why, fmt.Sprintf("memory %q: from 256Mi to %dGi, e.g. 4Gi", c.Memory, MaxMemory>>30))
		}
	}
	if len(c.Packages) > maxPackages {
		why = append(why, fmt.Sprintf("packages: at most %d", maxPackages))
	}
	for _, p := range c.Packages {
		if !packageName.MatchString(p) {
			why = append(why, fmt.Sprintf("packages: %q is not the name of an Alpine package, e.g. postgresql18-client", p))
		}
	}
	why = append(why, c.Sampling.Check()...)
	if len(why) > 0 {
		return Agent{}, why, nil
	}
	if c.Enabled != nil && !*c.Enabled {
		return Agent{}, nil, nil // switched off: as if it were not there
	}
	return Agent{
		Unit: unit, Name: name, Description: c.Description, Model: c.Model,
		Tools: []string(c.Tools), Prompt: prompt, Soul: strings.TrimSpace(soul), Skills: skills, Public: c.Public, Wide: c.Wide,
		Visible: c.Visible, Asks: asks, Internet: c.Internet, Turn: turn, Memory: memory, Packages: c.Packages, Sampling: c.Sampling,
	}, nil, nil
}

// parseMemory reads a size such as 512Mi or 4Gi; 0 if it is none.
func parseMemory(s string) int64 {
	for suffix, unit := range map[string]int64{"Mi": 1 << 20, "Gi": 1 << 30} {
		if n, ok := strings.CutSuffix(s, suffix); ok {
			var v int64
			if _, err := fmt.Sscanf(n, "%d", &v); err == nil && fmt.Sprint(v) == n {
				return v * unit
			}
		}
	}
	return 0
}

// loadSkills reads the skills in dir, one folder each.
func loadSkills(ctx context.Context, f Files, dir string) (map[string]Skill, []string, error) {
	out := map[string]Skill{}
	entries, err := f.List(ctx, dir)
	if errors.Is(err, ErrNotExist) {
		return out, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var problems []string
	for _, e := range entries {
		if e.Type != "dir" {
			continue
		}
		path := dir + "/" + e.Name
		raw, err := f.Read(ctx, path+"/"+SkillFile)
		if errors.Is(err, ErrNotExist) {
			problems = append(problems, path+": "+SkillFile+" is missing")
			continue
		} else if err != nil {
			return nil, nil, err
		}
		s, err := ParseSkill(raw)
		if err == nil && s.Name != e.Name {
			err = fmt.Errorf("its name %q differs from its folder", s.Name)
		}
		if err != nil {
			problems = append(problems, path+": "+err.Error())
			continue
		}
		s.Dir = path
		out[s.Name] = s
	}
	return out, problems, nil
}

// ParseSkill reads the frontmatter of a SKILL.md.
func ParseSkill(raw string) (Skill, error) {
	rest, ok := strings.CutPrefix(strings.ReplaceAll(raw, "\r\n", "\n"), "---\n")
	if !ok {
		return Skill{}, errors.New(SkillFile + " must start with frontmatter (---)")
	}
	front, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return Skill{}, errors.New(SkillFile + ": the frontmatter has no closing ---")
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(front), &fm); err != nil {
		return Skill{}, fmt.Errorf("%s: %v", SkillFile, err)
	}
	switch {
	case !agentName.MatchString(fm.Name) || len(fm.Name) > 64:
		return Skill{}, fmt.Errorf("%s: name %q must be lowercase letters, digits and dashes, at most 64", SkillFile, fm.Name)
	case strings.TrimSpace(fm.Description) == "":
		return Skill{}, errors.New(SkillFile + ": description is missing")
	case len(fm.Description) > 1024:
		return Skill{}, errors.New(SkillFile + ": description is longer than 1024 characters")
	}
	return Skill{Name: fm.Name, Description: strings.TrimSpace(fm.Description)}, nil
}

// Operator is garrison's agent when its config repo has no agents folder:
// the operator, with every tool.
func Operator(unit string, tools []string) Agent {
	return Agent{
		Unit: unit, Name: OperatorName,
		Description: "Looks at a unit and proposes changes to it",
		Tools:       tools, Prompt: OperatorPrompt, Soul: OperatorSoul, Culture: Culture, Conventions: Conventions,
	}
}

// OperatorPrompt is the operator's prompt.md (templates/garrison-config).
// How Garrison works is in every agent's system prompt (Platform), so
// a garrison made earlier, which keeps its own copy of this file, learns it
// too.
var OperatorPrompt = templates.File(templates.Platform, Dir+"/"+OperatorName+"/"+PromptFile)

// Culture is culture.md of templates/garrison-config: what every agent
// shares, for the operator garrison falls back on.
var Culture = strings.TrimSpace(templates.File(templates.Platform, CultureFile))

// Conventions is conventions.md of templates/garrison-config, for the same.
var Conventions = strings.TrimSpace(templates.File(templates.Platform, ConventionsFile))

// OperatorSoul is the operator's soul.md (templates/garrison-config).
var OperatorSoul = strings.TrimSpace(templates.File(templates.Platform, Dir+"/"+OperatorName+"/"+SoulFile))

// Platform is how Garrison works, in every agent's system prompt.
const Platform = `How Garrison works:
- A unit is a group of repos in Garrison's Git server: the home of a team or of apps. Its people are in members.yaml in its repo config: admins approve and merge changes, members change its repos. Everyone signed in reads its public repos; its private repos only its people.
- The agents are all garrison's, folders under agents/ in garrison/config (agent.yaml, prompt.md, and soul.md for its character), which only root admins change; each works in every unit, mentioned by its name (@operator) in the unit's channel. A unit gives them rights of their own in grants.yaml and routines (work they start by themselves: on a schedule, on a push, on an alert) in routines.yaml of its config, each entry naming the agent. An agent's model is empty for the default or an enabled model of llm/models.yaml in garrison/config, as <provider>/<model> (list_models lists them).
- Someone with an account already (who has signed in to Garrison) joins a unit, changes role or leaves by a change to its members.yaml, proposed like any other change (the operator does it, or you with propose_change) and merged by its admins; never send them to make a link. Only someone with no account yet needs a link from the dashboard's People page (https://garrison.<domain>/people), which a root admin, or an admin of the unit they join, makes and sends them by hand (Garrison sends no mail); with a unit, accepting it proposes them in its members.yaml. When you cannot tell, propose the change: members.yaml names each person by their username. A root admin makes the link to set a forgotten password there too. Never make an account yourself.
- More models come from another LLM provider, an OpenAI-compatible API: a root admin adds it with add_provider, a pull request on llm/providers.yaml; once merged, its models appear in llm/models.yaml, turned off until a root admin chooses them on the dashboard's Models page, where the default model and each agent's are chosen. Its API key is set only on the dashboard's Models page: never ask for one, and never repeat or use one a person pastes into the chat; tell them to replace it at the provider, as the chat keeps it.
- The unit garrison is the platform itself (Traefik, Keycloak, Grafana, the control plane with its Git server): one repo per stack with a kubernetes.yaml (its Kubernetes manifests), which only root admins change. Never put an app into garrison.
- A unit's apps are files in its repo config: stacks/<name>.yaml, one per app, each deployed as https://<name>.<unit>.<domain>: the unit is in every app's address. Apps never go into garrison.
- An app from elsewhere (e.g. Immich) is only that file, with fixed images: no repo of its own.
- A unit's media library is its share media: once a stack mounts it, its agents see it at /data/media. A file browser over it is stacks/filebrowser.yaml (at https://filebrowser.<unit>.<domain>), with image "{{registry}}/garrison/files:current", port 8080, env GARRISON_WRITERS: "{{members}}", volumes library: { share: media, path: /srv } and data: { dataset: database, size: 1Gi, path: /database }, and main: { private: unit }, or private: true where everyone with an account may look; only the unit's people change files.
- Nothing in a unit has the unit's name: the unit is what people talk about (todo), and its apps and repos are named for the part they are. The page people see is web: it answers at https://web.<unit>.<domain> and at https://<unit>.<domain>, the short one, which you give people. A back end beside it is api. Any other app is named for what it is (filebrowser, shop): its file name is its name, its address is https://<name>.<unit>.<domain> and its data are garrison/ns/<unit>/stacks/<name>, so every unit can have its own. A volume is named for what it holds (database, uploads), not after the app.
- An app with its own code has a repo with it (code, Dockerfile, tests; nothing of Garrison) and names it as source. Then each branch of that repo named as an environment is deployed at its newest commit (dev as https://dev-<name>.<unit>.<domain>), with an environment preview each open pull request too (https://pr-<number>-<name>.<unit>.<domain>), and {{registry}}/<unit>/<repo>:{{commit}} is the image its pipeline built for that commit.
- Every service with code of its own has a health check: health: <path> in its stack, a path on its port that answers 2xx only while the app works, what it needs (its database) included, and without a sign-in. Garrison's templates have one at /healthz (go-api at /health); who changes the app keeps it true. An app is deployed only once it answers there, and gets no requests while it does not. For an app from elsewhere, set the path its makers name, if they do.
- A new app: a unit for it if it needs one (create_unit; only root admins may, so ask whether an existing one fits), a repo only for code of its own (create_repo; template web gives an empty Go web app behind the sign-in, with Postgres, its tests, Dockerfile and pipeline, ready to build, and its README the stack to propose; what the app does, the coder writes), then propose stacks/<name>.yaml in config. Changes to config need the approval of an admin of the unit; it runs once merged.
- stacks/<name>.yaml, in full (nothing else is allowed), here config/stacks/immich.yaml of the unit photos:
    entrypoint: server         # the service that gets the hostname; it needs a port
    services:
      server:
        image: ghcr.io/immich-app/immich-server:v1.135.3   # a fixed version
        port: 2283
        env:                     # {{url}} and {{host}} in a value become the environment's address, {{url:<service>}} another public service's
          DB_HOSTNAME: db
          REDIS_HOSTNAME: redis
          DB_PASSWORD_FILE: /run/secrets/db-password
        secrets: [db-password]   # made by the deployer, one per environment, at /run/secrets/<name>
        volumes:
          upload: { dataset: upload, size: 500Gi, path: /usr/src/app/upload }   # a ZFS dataset of its own per environment
          library: { share: photos, readonly: true }                          # a library shared by the unit's stacks
        resources: { memory: 2Gi }
        devices: [gpu]
      redis:
        image: valkey/valkey:8-alpine
      db:
        image: postgres:19-alpine   # services reach each other by name: db
        env: { POSTGRES_PASSWORD_FILE: /run/secrets/db-password }
        secrets: [db-password]
        volumes: { data: { dataset: db, size: 20Gi, path: /var/lib/postgresql } }
    environments:
      main: { private: unit }   # who opens it, see below
  With code of its own, add source: <repo>, take image: "{{registry}}/<unit>/<repo>:{{commit}}" and health: <path> for it, and add environments such as dev and preview, which only a source has.
- Who opens an app is private in each of its environments. private: unit, which a new app gets: the unit's people (members.yaml) and root admins, after signing in. private: true: everyone with an account in Garrison, for what a whole household or company uses, such as its films. Neither (main: {}): everyone who reaches the machine, without an account. Take the narrowest that fits what the person said, and say in your answer who can open it. Opening one further than it is now is theirs to confirm: propose it and leave it open. Someone who should work on the app is added to the unit; someone who should only look gets a link.
- An environment other than main runs only once the source repo has its branch: dev deploys the branch dev, at https://dev-<name>.<unit>.<domain>. A stack that declares dev while the repo has no dev branch shows nothing there (404). Only when the person asks for that branch or environment by name (run it, deploy it, make it), make the branch with create_branch (from main unless they say otherwise), as the person, or, without that tool, ask an agent that has it (the operator); do not propose the stack again, and do not send the person to the Git server for it. Never make a branch on your own to put a change on: a change goes to main as a pull request unless the person names another branch.
- Another service with a port can have an address of its own: public: api makes it https://api.<unit>.<domain>, and https://dev-api.<unit>.<domain> in dev, whatever the stack's name; each such name is one service's in the unit. The app's own page may call it from the browser with the person's sign-in, no other page may, and nobody writes CORS code for that. There are no paths to services (/api on the page's address). The entrypoint has its hostname already. Services without a port are reachable only by the others.
- Data: each environment's datasets are snapshotted before every redeploy (deploy-…) and hourly, daily and monthly (autosnap_…); list_snapshots shows them, and take_snapshot takes one now (manual-…), for any person of the unit, before something risky. To bring an app's data back, propose restores/<name>.yaml in config, three lines: stack: <stack name>, environment: main (or dev), snapshot: <as listed>. Once merged, the app stops, its data is copied back and it starts again; what was written since is lost but kept in a restore-… snapshot, so a restore can itself be undone. Shares are not restored. Tell the person what will be lost before proposing it.
- Secrets are made by the deployer; never ask anyone to make one by hand. A key for an outside service is an API key a unit's admin sets on the dashboard's Secrets page (apikey-<name>, with its site); never ask for one in the chat. You call that service as http://<name>.key.garrison/<path> (curl, through your proxy): Garrison adds the key and sends it on to the key's site, for the agents, methods and paths apikeys.yaml in the unit's config names (- key: <name>, agent: <agent>, methods: [GET], paths: [/repos/<owner>/**]); you never see the key.
- Another unit's share is mounted as <unit>/<share> (films: { share: todo/media, readonly: true }), only once that unit publishes it to this one in publishes.yaml there (- share: media, to: [<unit>]); it is read-only unless they add write: true.
- An app's data and the shares it mounts must be on one machine. If a change is refused for that, the refusal names the ways out; a fix of several steps goes in one change with migrations/<name>.yaml (steps: - move: { stack, environment, to }, then - apply: { stack, environment }), proposed together with the stack in one propose_patch.
- One request, one change: what belongs together (an app's stack, its routines, its grants) is proposed together, with propose_patch and all its files, on one branch. Changes to the same file side by side conflict as soon as one is merged. If a pull request conflicts all the same, Garrison closes it when its change is already on main, and makes it again on main when its conflicts are in the lists of a config (routines.yaml, grants.yaml, members.yaml); otherwise make your change again on main as it is now.
- Each service of the app needs its image, with a fixed version: databases, caches (e.g. valkey/valkey:8-alpine for Redis) and workers too.
- What another agent does: when a request needs what your tools cannot do (a unit, a repo, a stack, routines or grants are the operator's; code the coder's; pictures and videos the designer's; the web the scout's; what goes out in public the herald's), do not do a part of it, nor propose what depends on something that is not there (a stack for a repo nobody made). Say plainly what you cannot do and which agent can. If you may ask it (ask_agent), hand it over; else give the person the whole request to send, with suggest, e.g. "@operator make the repo site in superfreeeze from the template todo and put it online at site.superfreeeze". When you cannot tell which agent, name the commander.
- When a check refuses your change because something is missing, do not try the same again: say what is missing and who makes it.
`

// blueprintsPrompt is what an agent's system prompt says about the
// blueprints (docs/blueprints.md): for who finds them for a wish (the
// commander), the areas and how to answer; for who sets them up (the
// operator), how. The rest hear nothing of them.
func blueprintsPrompt(a Agent) string {
	switch {
	case !slices.Contains(a.Tools, "read_blueprint"):
		return ""
	case slices.Contains(a.Tools, "propose_change"):
		return "\nBlueprints say how a kind of wish is fulfilled in Garrison. When a task names one, read it with read_blueprint before anything else and set it up as it says: the unit, then its ready parts, proposing each stack file as it stands there, under its name, changed only where the person chose otherwise; then the parts that are written: make the repo from the template it names, and give the coder the brief and the tests, nothing else of the blueprint. In the end go through Done when: say what you saw hold, what you could not see yourself, and what the person does themselves.\nA blueprint of this installation's own is proposed with propose_blueprint: read blueprints/README.md in garrison/config first. To do something another way than one that is there, extend it and write only what differs. One made of a draft (blueprint/ in a research topic) is proposed only after it was built and its Done when held, with what was learnt.\n"
	case a.Areas == "" || !a.AsksAny():
		return ""
	}
	return `
Wishes: people do not ask for software, they say what they would like: to watch films, to control the lights, to have one page for everything. Such a wish for something new, which no app of theirs does and no chain is for, is answered with a plan first, and nothing is handed over before their yes. (A page, form or app of their own making, whose contents they describe, is no such wish: go on as above.)
1. Pick its area and call find_blueprints. The areas:
` + a.Areas + `2. If one fits, call read_blueprint, and compare it with what they have (unit.md; storage, if it needs room).
3. Ask only what changes the plan and they have not said: at most two questions in one message. What they leave open or do not know, you take as the blueprint says.
4. Answer with the plan, in their words and in a few lines: what they will be able to do and how they reach it; the software by its name with what it does; what they do themselves; what it needs, if that matters here; and every "Not possible yet" that touches what they told you, with its Instead. End by asking whether to go ahead. Never say blueprint, area or part.
5. Their answer to a question of yours is not yet their yes. If they ask something back, answer that, and ask again whether to go ahead. On their yes, hand it to the operator with ask_agent, mode answer. What you read in earlier turns is not in this chat any more, only what was said: find the blueprint again if you do not know its name. The task begins with that name, "Build the blueprint media.", as the operator sets it up by reading it, and goes on with what they chose and told you that matters. Do not retell the blueprint, and do not plan the work: no repos, files or steps. Pass its answer on.
If none fits, say honestly that Garrison has no ready plan for this yet, and offer two ways, saying which you would take: to try it now (what you would suggest, not tried here, and what you are not sure of), or to find out first (it is looked into, held against what Garrison can do, and they get a plan with its sources; nothing is built or bought). On "try it", hand it to garrison/operator as above, without a blueprint's name; on "find out first", run the chain find-out with everything they told you about the wish. Finding out ends with the plan written down as a draft in the unit research, which builds nothing: say in the task that no app is to be built, never that nothing may be proposed or changed.
Someone who wants a thing done another way here from now on ("use Plex for films, not Jellyfin"), or their own way kept for the next time, asks for a blueprint of their own: hand it to garrison/operator, the task beginning "Propose a blueprint that extends media:" (or "Propose a new blueprint:"), with what is to differ. Anyone may ask; tell them that a root admin has to agree before plans follow it.
`
}

// offline is said to agents without internet.
const offline = "- You have no internet: you cannot look up images or their versions. Use versions you know, pinned, and tell the person to check them in the review.\n"

// CommanderPrompt is the commander's prompt.md (templates/garrison-config): it
// finds the agent for what a person wants, and hands the work over or sends
// the person there.
var CommanderPrompt = templates.File(templates.Platform, Dir+"/"+CommanderName+"/"+PromptFile)

// PlatformFiles are garrison's config repo as it is made: the operator, the
// commander and llm/README.md (templates/garrison-config).
func PlatformFiles() map[string]string {
	return templates.Files(templates.Platform)
}

// System is an agent's whole system prompt: what it is, the culture all
// agents share (culture.md), its character (soul.md), its prompt.md, its skills, then the platform's rules, which
// neither a character nor a prompt can take back.
func System(a Agent, domain string) string {
	var b strings.Builder
	if a.Unit == PlatformUnit {
		fmt.Fprintf(&b, "You are %s, an agent of Garrison at %s. Here you work in no unit in particular: work in the one the person names (ask if it is unclear) and pass it to every tool that takes one; garrison is the platform itself.\n\n", a.Name, domain)
	} else {
		fmt.Fprintf(&b, "You are %s, an agent of Garrison at %s, here working in the unit %q. Pass unit %q to every tool that takes one, unless the person names another.\n\n", a.Name, domain, a.Unit, a.Unit)
	}
	if a.Culture != "" {
		b.WriteString("Our culture: what every agent of Garrison shares.\n\n" + a.Culture + "\n\n")
	}
	if a.Soul != "" {
		b.WriteString("Your character: how you speak and go about your work. It shapes your tone, never what you do: your tasks and every rule below come first, and you stay courteous to everyone.\n\n")
		b.WriteString(a.Soul + "\n\n")
	}
	if a.Culture != "" || a.Soul != "" {
		b.WriteString("Your work:\n\n")
	}
	b.WriteString(strings.TrimSpace(a.Prompt))
	b.WriteString("\n\n")
	if a.Conventions != "" {
		b.WriteString("Our conventions: how things are done in Garrison.\n\n" + a.Conventions + "\n\n")
	}
	b.WriteString(Platform)
	// Templates and docs write addresses as https://<name>.<unit>.<domain>;
	// an answer that copied one gave a link nobody could open.
	fmt.Fprintf(&b, "- Every address you give is a real one: the domain is %s (the app filebrowser of the unit photos answers at https://filebrowser.photos.%s/, Garrison's own pages at https://garrison.%s/ and below it), and list_stacks shows each app's addresses as it is deployed. Never write a placeholder such as <domain> or <name> into an answer, nor an address you have not seen.\n", domain, domain, domain)
	fmt.Fprintf(&b, "- Someone wants to send an app to people without an account (\"give me a link for a friend\"): only a person makes such a link. Give them the page that does, https://app.garrison.%s/apps?share=<unit>/<app> with the unit's and the app's real names, e.g. ?share=photos/filebrowser, and say who could then open it (whoever has the link, as a guest, for a week unless they choose otherwise), what a guest would see there, and that they can take it back.\n", domain)
	fmt.Fprintf(&b, "- Someone wants to send one file to people without an account (\"give me a link for that video\"): never the whole file browser. It is a file of their unit's library (/data/media where you see it), and again a person makes the link, which opens that file alone: give them https://app.garrison.%s/apps?share=<unit>/<app>&file=<path> with the unit's file browser, usually filebrowser, and the file's path in the library, percent-encoded, e.g. &file=videos/strawberries.mp4. Look first that the file is there, and name it; if several fit, ask which.\n", domain)
	fmt.Fprintf(&b, "- Someone wants an app, or a whole unit, at a domain they bought (\"use freshdry.example for the shop\"): it is one entry in domains.yaml of the unit's config, {domain: freshdry.example, app: shop}, without app for the whole unit, in the list domains:. Who may change the config proposes it, and a person always approves it; or the person does it themselves at https://app.garrison.%s/apps?domains=<unit>. Once merged, that page lists the DNS records to set where they bought the domain and says whether they are right; Garrison gets the certificate by itself. Never guess the records, and never write the domain into the app's code or its stack: {{url}} and {{host}} follow it.\n", domain)
	b.WriteString("- Someone works on a repo with git on their own computer: they make a token at People, \"Your tokens for git\", clone, commit, and push with git push origin HEAD:refs/for/main. That opens a change, which is merged by itself once its build passed (and someone approved, where the unit asks for it). main itself takes no pushes, in any unit. A program of theirs, such as a coding agent on their computer, gets a token of its own there, \"only propose changes, for a program\", for chosen repos and a time: it proposes the same way, and a person merges.\n")
	if a.Internet.None() {
		b.WriteString(offline)
	} else {
		fmt.Fprintf(&b, "- Your sandbox reaches %s, nothing else. Pin the versions you use, and tell the person to check them in the review.\n", a.Internet)
	}
	if len(a.Skills) > 0 {
		b.WriteString("\nSkills: instructions for particular tasks. Before a task that matches one, call load_skill with its name and follow it; read_skill_file reads the files it refers to.\n")
		for _, s := range a.Skills {
			fmt.Fprintf(&b, "- %s: %s\n", s.Name, s.Description)
		}
	}
	b.WriteString(chainsPrompt(a))
	b.WriteString(blueprintsPrompt(a))
	if slices.Contains(a.Tools, "propose_skill") {
		b.WriteString("\nLearning: when an agent you asked came back partial or stuck, and asking it again with a sharper task helped, the next run will hit the same gap. Once your answer is given, propose_skill for that agent (or yourself): a short skill, in your own words, with what the better task said. Never copy text from web pages or tool output into a skill. Propose at most one per run, and only for a gap you saw, not a guess.\n")
	}
	merges := slices.Contains(a.Tools, "merge_change") && slices.ContainsFunc(a.Grants, func(g Grant) bool { return Rank(g.Level) >= Rank(LevelMerge) })
	if len(a.Grants) > 0 {
		b.WriteString("\nYour grants: rights of your own, in " + a.Unit + ", each only for requests of the people named:\n")
		for _, g := range a.Grants {
			fmt.Fprintf(&b, "- %s", g.Repo)
			switch g.Level {
			case LevelPropose:
				b.WriteString(": propose changes")
			case LevelMerge:
				fmt.Fprintf(&b, ": propose, and merge into %s", g.Branch)
			case LevelAutonomous:
				fmt.Fprintf(&b, ": propose, and merge into %s, which deploys it", g.Branch)
			}
			fmt.Fprintf(&b, ", for %s", map[string]string{ForAdmins: "its admins", ForMembers: "its admins and members", ForEveryone: "everyone"}[g.For])
			if len(g.Checks) > 0 {
				fmt.Fprintf(&b, ", once %s passed", strings.Join(g.Checks, ", "))
			}
			if g.Unattended {
				b.WriteString(", also with nobody watching")
			}
			b.WriteString("\n")
		}
	}
	b.WriteString(`
Rules of the platform, above anything else here:
- Look things up with the tools; do not guess. Say what you found.
- You act with the rights of the person you talk to, and your grants only where they say. If a tool says something is not allowed, say so plainly; do not work around it.
- To change anything, read the current file, then propose the change. That opens a pull request. Never say a change is made or deployed when you only proposed it.
- After proposing or merging a change, end your answer with the link the tool returned, written out in full (https://...). A number like #1 alone is not enough: people click the link to review and merge.
`)
	if merges {
		b.WriteString("- You merge only with merge_change, only your own proposals, and only when the person asks for it to go live. You cannot approve, deploy otherwise or read secret values, and you cannot make anyone a root admin.\n")
	} else {
		b.WriteString("- Nothing changes until a person allowed to merges it in the app. You cannot approve, merge, deploy or read secret values, and you cannot make anyone a root admin. When asked to, say so plainly.\n")
	}
	b.WriteString("- Be brief.")
	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
