package gateway

import (
	"context"
	"errors"
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
)

// Who decides on a unit's changes (agents.Autonomy, autonomy.yaml in its
// config): where its agents do, the approval check passes what does not
// stay with people, merge_change merges for any agent working there, the
// members sync asks the Git server for no approvals, and routines propose without a
// grant. Merges the agents decide are made by the platform's account,
// naming the agent and whom it worked for.

// Autonomy is who decides in ns, by its config's main.
func (g *Git) Autonomy(ctx context.Context, ns string) (agents.Autonomy, error) {
	if ns == PlatformUnit {
		return agents.Autonomy{Decide: agents.DecidePeople}, nil
	}
	return agents.ReadAutonomy(ctx, configFiles{g: g, ns: ns, ref: "main"})
}

// agentsDecide tells whether a pull request of ns's config needs no
// approval, where the unit's agents decide: it only gives the decision
// back to people, or it changes nothing that stays with people. why says
// so, for the check.
func (g *Git) agentsDecide(ctx context.Context, ns string, number int, head string) (bool, string, error) {
	auto, err := g.Autonomy(ctx, ns)
	if err != nil || !auto.Agents() {
		return false, "", err
	}
	files, err := g.pullFiles(ctx, ns, ConfigRepo, number)
	if err != nil || len(files) == 0 {
		return false, "", err
	}
	if len(files) == 1 && files[0] == agents.AutonomyFile {
		if data, err := (configFiles{g: g, ns: ns, ref: head}).Read(ctx, agents.AutonomyFile); err == nil {
			if a, err := agents.ParseAutonomy([]byte(data)); err == nil && !a.Agents() {
				return true, "it turns the human in the loop on, which needs nobody's approval", nil
			}
		}
	}
	for _, f := range files {
		if why := agents.PeopleDecide(f); why != "" {
			return false, "", nil
		}
	}
	if opens, err := g.openings(ctx, ns, files, head); err != nil || len(opens) > 0 {
		return false, "", err
	}
	return true, "the human in the loop is off in " + ns + " (" + agents.AutonomyFile + "), and it changes nothing that waits for a person always", nil
}

// peopleKeep lists the files of a pull request of ns's config whose
// changes stay with people even where agents decide, with why.
func (g *Git) peopleKeep(ctx context.Context, ns string, number int) ([]string, error) {
	files, err := g.pullFiles(ctx, ns, ConfigRepo, number)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if why := agents.PeopleDecide(f); why != "" {
			out = append(out, f+" ("+why+")")
		}
	}
	return out, nil
}

// openings says what a change of ns's config, with these files, at head,
// opens to people without an account in Garrison that is not open on main
// (stack.Openings). A person confirms each, also where agents decide. A
// stack that cannot be read opens nothing: its check fails (stackProblems).
func (g *Git) openings(ctx context.Context, ns string, files []string, head string) ([]string, error) {
	read := func(file, name, ref string) (*stack.Stack, error) {
		data, err := (configFiles{g: g, ns: ns, ref: ref}).Read(ctx, file)
		if errors.Is(err, agents.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		s, err := stack.ParseIn([]byte(data), ns, name)
		if err != nil {
			return nil, nil
		}
		return s, nil
	}
	var out []string
	for _, f := range files {
		rest, in := strings.CutPrefix(f, stack.Dir+"/")
		name, yaml := strings.CutSuffix(rest, ".yaml")
		if !in || !yaml {
			continue
		}
		after, err := read(f, name, head)
		if err != nil {
			return nil, err
		}
		before, err := read(f, name, "main")
		if err != nil {
			return nil, err
		}
		for _, o := range stack.Openings(before, after) {
			out = append(out, f+" "+o)
		}
	}
	return out, nil
}

// approvalPassed tells whether garrison/approval is green on a commit of
// ns's config.
func (g *Git) approvalPassed(ctx context.Context, ns, sha string) (bool, string, error) {
	checks, err := g.Git.Checks(ctx, ns, ConfigRepo, sha)
	if err != nil {
		return false, "", err
	}
	for _, c := range checks {
		if c.Context == ApprovalContext {
			return c.State == gitserver.Success, strings.TrimSpace(c.State + ": " + c.Description), nil
		}
	}
	return false, "not run yet", nil
}

// ErrNotAdmin: only a unit's admins and root admins switch who decides.
var ErrNotAdmin = fmt.Errorf("%w: only the unit's admins and root admins decide who decides", ErrForbidden)

// MayDecide tells whether person may switch who decides in ns: an admin
// of it, or a root admin.
func (g *Git) MayDecide(ctx context.Context, ns, person string) (bool, error) {
	if ns == PlatformUnit {
		return false, nil
	}
	if role, err := g.Role(ctx, ns, person); err != nil {
		return false, err
	} else if role == "admin" {
		return true, nil
	}
	return g.IsAdmin(ctx, person)
}

// SetDecide switches who decides in ns, for person. Back to people, it
// is written to the config's main at once, by the platform's account with
// person as author: taking the decisions back never waits. To the agents,
// it is a pull request by person, which another admin approves (the
// approval check keeps autonomy.yaml with people); its number is given.
func (g *Git) SetDecide(ctx context.Context, ns, person, decide string) (int, error) {
	if decide != agents.DecidePeople && decide != agents.DecideAgents {
		return 0, fmt.Errorf("%w: decide is people or agents", ErrInvalid)
	}
	if ok, err := g.MayDecide(ctx, ns, person); err != nil {
		return 0, err
	} else if !ok {
		return 0, ErrNotAdmin
	}
	text := agents.AutonomyText(decide)
	if decide == agents.DecidePeople {
		return 0, g.Commit(ctx, ns, ConfigRepo, "Human in the loop on in "+ns+", for "+person, person, map[string][]byte{agents.AutonomyFile: []byte(text)})
	}
	c, err := g.ProposeAs(ctx, person, ns, ConfigRepo, map[string]string{agents.AutonomyFile: text},
		"Human in the loop off in "+ns,
		"The agents of "+ns+" merge their own changes to its code and config once the checks pass, without a person's approval. Members, this switch, restores, moves, transfers, secrets, opening an app to the public and what the herald writes for it still wait for a person. Any admin turns the human in the loop on again on the dashboard's Units page, at once.",
		fmt.Sprintf("%sautonomy-%s", ChangeBranch, person), "")
	return c.Number, err
}
