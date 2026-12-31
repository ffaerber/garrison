package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/sandbox"
)

// findSpec is the tool find_agents, for an agent that may ask others: whom
// it may hand work to, for this person, here.
var findSpec = toolSpec{
	Name:        "find_agents",
	Description: "Lists the agents you may hand work to with ask_agent, for this person and here, as they work in your unit: what each does, its tools, skills and rights there. Call it when you do not know which agent fits.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			// Not "unit": agents are told to pass their own to every
			// tool that takes one.
			"in_unit": map[string]any{"type": "string", "description": "the unit the request is about: its agents as they work there, with its rights, its repos, and the link to its page in the app; leave it out for the one you work in"},
		},
		"additionalProperties": false,
	},
}

// findAgents runs find_agents for the sandbox c: the agents its agent may
// ask that its person may use and that may answer in this chat.
func (s *Server) findAgents(ctx context.Context, c sandbox.Caller, raw json.RawMessage) (string, bool) {
	var in struct {
		Unit string `json:"in_unit"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return "error: find_agents takes only in_unit", true
		}
	}
	asker, ok, err := s.Agents.Get(ctx, c.Agent)
	if err != nil || !ok {
		return "error: cannot read your own agent folder", true
	}
	list, err := s.Agents.All(ctx)
	if err != nil {
		return "error: " + err.Error(), true
	}
	var b strings.Builder
	// The unit's repos: whether "the app" could mean several.
	if in.Unit != "" {
		fmt.Fprintf(&b, "The unit %s.\n", in.Unit)
		s.writeRepos(ctx, &b, c.Person, in.Unit)
		b.WriteString("\n")
	}
	ns := asker.Unit
	if in.Unit != "" {
		ns = in.Unit
	}
	n := 0
	for _, a := range list {
		if a.Unit != ns || !asker.MayAsk(a.ID()) || inChain(c.Run.Chain, a.Name) {
			continue
		}
		if why, err := s.mayAnswer(ctx, c, a); err != nil {
			return "error: " + err.Error(), true
		} else if why != "" {
			continue
		}
		n++
		describe(&b, a, ns != asker.Unit)
	}
	if n == 0 {
		b.WriteString("There is no agent you may ask for this person here.")
		if in.Unit != "" {
			b.WriteString(" Try without in_unit.")
		}
	} else if ns != asker.Unit {
		fmt.Fprintf(&b, "\nTo ask one of these working in %s, name it as %s/<agent> in ask_agent.", ns, ns)
	}
	// Where to send the person to talk to them.
	if in.Unit != "" && s.Poster != nil {
		if url, err := s.Poster.UnitChannel(ctx, ns); err == nil && url != "" {
			fmt.Fprintf(&b, "\nThe page of %s in the app, where its people talk to its agents: %s", ns, url)
		}
	}
	return strings.TrimSpace(b.String()), false
}

// writeRepos writes the repos of the unit ns that person may see, so
// that an agent asked about "the app" knows whether there are several.
// Without the Git server, or when they cannot be read, it writes nothing.
func (s *Server) writeRepos(ctx context.Context, b *strings.Builder, person, ns string) {
	apps, ok := s.appRepos(ctx, person, ns)
	if !ok {
		return
	}
	switch len(apps) {
	case 0:
		fmt.Fprintf(b, "It has no app repos yet, only %s/config.\n", ns)
	case 1:
		fmt.Fprintf(b, "Its one app repo is %s/%s; its stacks are in %s/config.\n", ns, apps[0], ns)
	default:
		fmt.Fprintf(b, "Its app repos are %s; its stacks are in %s/config. For a change whose words name none of them (\"the app\", \"the page\", \"the background\"), ask the person which one, naming them, before you hand it over, even if only one runs or seems to fit: what a repo is for is theirs to say. A question that only looks needs no choice: answer it for each.\n", strings.Join(apps, ", "), ns)
	}
}

// appRepos lists the repos of the unit ns that hold apps and that person
// may see, each with its description; false when they cannot be read.
func (s *Server) appRepos(ctx context.Context, person, ns string) (apps []string, ok bool) {
	if s.Git == nil || person == "" {
		return nil, false
	}
	repos, err := s.Git.Repos(ctx, person, ns)
	if err != nil || len(repos) == 0 {
		return nil, false
	}
	for _, r := range repos {
		if r.Archived || r.Name == "config" {
			continue
		}
		app := r.Name
		if d := strings.TrimSpace(r.Description); d != "" {
			app += " (" + d + ")"
		}
		apps = append(apps, app)
	}
	return apps, true
}

// whichUnit is ask_agent's answer when an agent working in garrison, the
// commander above all, asks one by its bare name, which then works in
// garrison too, without the rights and notes of the unit the work is for:
// once a turn, that the unit belongs in the name. "" otherwise.
func (s *Server) whichUnit(c sandbox.Caller, home, named string) string {
	if c.Run.Unattended || home != agents.PlatformUnit || strings.Contains(named, "/") || !strings.HasPrefix(c.Chat, AppChatPrefix) || c.Run.Asks.See("") {
		return ""
	}
	return fmt.Sprintf("not handed over yet: say in which unit %s is to work. For work on a unit, call ask_agent again with <unit>/%s, so that it has that unit's rights and notes; with %s/%s only for Garrison itself, or for what belongs to no unit yet.", named, named, agents.PlatformUnit, named)
}

// unitWords find the unit someone names as one: "the unit media", "our
// media unit". Two of them, as one would take "the unit" and miss the name.
var unitWords = []*regexp.Regexp{regexp.MustCompile(`(?i)\bunit\s+([a-z0-9][a-z0-9-]*)`), regexp.MustCompile(`(?i)\b([a-z0-9][a-z0-9-]*)\s+unit\b`)}

// itsUnit is ask_agent's answer when the commander sends one of garrison's
// own agents, target, on a request whose words name another unit of the
// person's: once a turn, that the unit's own is meant, which has its rights
// and shows in its feed. The operator is garrison's: it sets units up. ""
// otherwise.
func (s *Server) itsUnit(ctx context.Context, c sandbox.Caller, home string, target agents.Agent) string {
	name := agents.NameOf(target.ID())
	if c.Run.Unattended || home != agents.PlatformUnit || target.Unit != agents.PlatformUnit || name == "operator" || !strings.HasPrefix(c.Chat, AppChatPrefix) {
		return ""
	}
	var named [][]string
	for _, words := range unitWords {
		named = append(named, words.FindAllStringSubmatch(c.Run.Task, -1)...)
	}
	for _, m := range named {
		ns := strings.ToLower(m[1])
		if ns == agents.PlatformUnit {
			continue
		}
		if _, ok := s.appRepos(ctx, c.Person, ns); !ok || c.Run.Asks.See("unit "+ns) {
			continue
		}
		return fmt.Sprintf("not handed over yet: %s asks about the unit %s, and %s works for Garrison itself. Call ask_agent again with %s/%s, so that it has that unit's rights and notes and its people see it; as you did only if the work is not on %s.", c.Person, ns, target.ID(), ns, name, ns)
	}
	return ""
}

// whichApp is ask_agent's answer when an agent hands a person's request to
// one working in another unit, ns, that has several apps, and their words
// name none of them: once a turn, which there are beside what the person
// wrote, so that it asks which is meant. "" when nothing is to be said. The
// commander's prompt and find_agents tell it to ask too, but having read
// both it still took the app that seems to fit for the one meant. What the
// person writes next in that chat is their answer, in whatever words ("the
// todo list, its page"), and is not refused: they are asked once.
func (s *Server) whichApp(ctx context.Context, c sandbox.Caller, home, ns string) string {
	if c.Run.Unattended || ns == home || !strings.HasPrefix(c.Chat, AppChatPrefix) {
		return ""
	}
	apps, ok := s.appRepos(ctx, c.Person, ns)
	if !ok || len(apps) < 2 {
		return ""
	}
	named := slices.ContainsFunc(apps, func(app string) bool {
		name, _, _ := strings.Cut(app, " ")
		return namesApp(c.Run.Task, ns, name)
	})
	told := c.Run.Asks.See(ns)
	asked := c.Chat + "\x00" + ns
	_, answers := s.askedApp.LoadAndDelete(asked)
	// Asked by the commander of its own accord, unrefused, is asked too: told
	// "the todo list, its page", it was refused, and asked a second time.
	if q, ok := s.lastAsked.Load(c.Chat); ok && !answers {
		answers = slices.ContainsFunc(apps, func(app string) bool {
			name, _, _ := strings.Cut(app, " ")
			return namesApp(q.(string), ns, name)
		})
	}
	if named || told || answers {
		return ""
	}
	s.askedApp.Store(asked, true)
	return fmt.Sprintf("not handed over yet: %s has several app repos: %s, and %s's message names none of them: %q. If this is a change and %s did not say earlier in this chat which one, end your turn now by asking which, naming them all, even if only one runs, has code or seems to fit: that is not yours to decide. Only if they said it already, or this only looks, or it is about none of them, call ask_agent again as you did.", ns, strings.Join(apps, ", "), c.Person, shorten(strings.TrimSpace(c.Run.Task), 300), c.Person)
}

// noteAsked keeps the answer of the chat's turn that just ended while it asks
// the person something: their next message replies to it (whichApp).
func (s *Server) noteAsked(chat, answer string) {
	if anyQuestion(answer) == "" {
		s.lastAsked.Delete(chat)
		return
	}
	s.lastAsked.Store(chat, answer)
}

// namesApp tells whether text names the repo ns/name: as ns/name, or by its
// name as a word of its own, unless that is what people call any app.
func namesApp(text, ns, name string) bool {
	text, name = strings.ToLower(text), strings.ToLower(name)
	plain := slices.Contains([]string{"app", "web", "page", "site", "website"}, name)
	return slices.ContainsFunc(strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_/", r)
	}), func(w string) bool {
		return w == strings.ToLower(ns)+"/"+name || w == name && !plain
	})
}

// inChain tells whether the agent name is part of a run already, in any
// unit.
func inChain(chain []string, name string) bool {
	return slices.ContainsFunc(chain, func(id string) bool { return agents.NameOf(id) == name })
}

// describe writes what an agent is for, to choose it by; elsewhere: it works
// in another unit than the asker's, and is listed as ask_agent takes it,
// <unit>/<agent>, to copy rather than to put together.
func describe(b *strings.Builder, a agents.Agent, elsewhere bool) {
	desc := strings.TrimSpace(a.Description)
	if desc == "" {
		desc = "(no description)"
	}
	name := a.Name
	if elsewhere {
		name = a.ID()
	}
	fmt.Fprintf(b, "- %s: %s\n", name, desc)
	if len(a.Tools) > 0 {
		fmt.Fprintf(b, "  tools: %s\n", strings.Join(a.Tools, ", "))
	}
	if len(a.Skills) > 0 {
		var skills []string
		for _, sk := range a.Skills {
			skills = append(skills, sk.Name+" ("+sk.Description+")")
		}
		fmt.Fprintf(b, "  skills: %s\n", strings.Join(skills, "; "))
	}
	if len(a.Asks) > 0 {
		fmt.Fprintf(b, "  asks: %s\n", strings.Join(a.Asks, ", "))
	}
	for _, c := range a.Chains {
		if c.Lead == a.Name {
			fmt.Fprintf(b, "  leads the chain %s: %s (for: %s); ask it to run the chain %s\n", c.Name, c.Description, c.When, c.Name)
		}
	}
	for _, g := range a.Grants {
		where := g.Repo
		if g.Branch != "" {
			where += " into " + g.Branch
		}
		fmt.Fprintf(b, "  may %s on %s/%s, for %s\n", g.Level, a.Unit, where, grantFor(g.For))
	}
}

func grantFor(f string) string {
	if f == "" {
		return agents.ForMembers
	}
	return f
}
