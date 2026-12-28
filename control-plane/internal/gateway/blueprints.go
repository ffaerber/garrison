package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/blueprints"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/stack"
)

// The blueprints for the agents (find_blueprints, read_blueprint): how
// wishes are fulfilled in Garrison, from garrison/config's main.

// blueprintSource reads them from a config repo.
type blueprintSource struct{ agents.Files }

func (s blueprintSource) entries(ctx context.Context, dir, kind string) ([]string, error) {
	entries, err := s.List(ctx, dir)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range entries {
		if e.Type == kind {
			out = append(out, e.Name)
		}
	}
	return out, err
}

func (s blueprintSource) Dirs(ctx context.Context, dir string) ([]string, error) {
	return s.entries(ctx, dir, "dir")
}

func (s blueprintSource) Names(ctx context.Context, dir string) ([]string, error) {
	return s.entries(ctx, dir, "file")
}

// blueprint answers find_blueprints and read_blueprint.
func (t *Tools) blueprint(ctx context.Context, agent *agents.Agent, name string, a args) (string, error) {
	files, err := blueprints.Collect(ctx, blueprintSource{configFiles{g: t.Git, ns: PlatformUnit, ref: "main"}})
	if err != nil {
		return "", err
	}
	return AnswerBlueprint(files, agent, name, a.Area, a.Name)
}

// AnswerBlueprint answers the tool from garrison/config's files. Who can
// propose a change (the operator) reads how to build it too; a nil agent,
// a person's own MCP client, all.
func AnswerBlueprint(files map[string]string, agent *agents.Agent, tool, area, name string) (string, error) {
	var out string
	var err error
	if tool == "find_blueprints" {
		out, err = blueprints.Find(files, area)
	} else {
		out, err = blueprints.Show(files, name, agent == nil || slices.Contains(agent.Tools, "propose_change"))
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return out, nil
}

// BlueprintBranch starts the branch of every blueprint an agent proposes:
// a merge of one changes files of that blueprint's folder and nothing else.
const BlueprintBranch = "blueprint/"

// maxBlueprint is how large a blueprint's files may be together.
const maxBlueprint = 64 << 10

// proposeBlueprint runs propose_blueprint for agent, working for p.
func (t *Tools) proposeBlueprint(ctx context.Context, p Person, agent *agents.Agent, a args) (string, error) {
	if agent == nil {
		return "", refused{"propose_blueprint is an agent's tool"}
	}
	if !blueprints.ValidName(a.Name) {
		return "", fmt.Errorf("%w: %q is not a blueprint's name, e.g. photos", ErrInvalid, a.Name)
	}
	if strings.TrimSpace(a.Description) == "" {
		return "", fmt.Errorf("%w: say in description why, and whether it was built and works", ErrInvalid)
	}
	if len(a.Files) == 0 {
		return "", fmt.Errorf("%w: files is empty: give blueprint.yaml, and stacks/<stack>.yaml for each ready part", ErrInvalid)
	}
	files, err := blueprints.Collect(ctx, blueprintSource{configFiles{g: t.Git, ns: PlatformUnit, ref: "main"}})
	if err != nil {
		return "", err
	}
	_, _, before := blueprints.Load(files)
	dir, size := blueprints.Dir+"/"+a.Name+"/", 0
	var changes []gitserver.FileChange
	for _, f := range slices.Sorted(maps.Keys(a.Files)) {
		st, isStack := strings.CutPrefix(f, stack.Dir+"/")
		if f != blueprints.File && (!isStack || !strings.HasSuffix(st, ".yaml") || strings.Contains(st, "/")) {
			return "", fmt.Errorf("%w: a blueprint has %s and %s/<stack>.yaml, not %q", ErrInvalid, blueprints.File, stack.Dir, f)
		}
		size += len(a.Files[f])
		files[dir+f] = a.Files[f]
		changes = append(changes, gitserver.FileChange{Path: dir + f, Content: []byte(a.Files[f])})
	}
	if size > maxBlueprint {
		return "", fmt.Errorf("%w: the blueprint is %d KB; keep it under %d KB", ErrInvalid, size>>10, maxBlueprint>>10)
	}
	// Only new mistakes are this change's: also one that breaks a blueprint
	// made of this one.
	_, _, after := blueprints.Load(files)
	after = slices.DeleteFunc(after, func(s string) bool { return slices.Contains(before, s) })
	if len(after) > 0 {
		return "", fmt.Errorf("%w: nothing was proposed: %s. The README of blueprints/ in garrison/config shows every key", ErrInvalid, strings.Join(after, "; "))
	}
	if _, ok := files[dir+blueprints.File]; !ok {
		return "", fmt.Errorf("%w: %s is missing", ErrInvalid, blueprints.File)
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = "The blueprint " + a.Name
	}
	note := fmt.Sprintf("Proposed by the agent %s, working for %s, through propose_blueprint. It changes only %s. People trust a plan Garrison suggests: read its stacks and briefs as you would read code. A root admin reviews it; it is never merged by itself.", agent.ID(), p.asker(), dir)
	branch := fmt.Sprintf("%s%s-%d", BlueprintBranch, a.Name, time.Now().UnixNano()/1e6)
	// The platform's account opens it, as propose_chain's: no person of a
	// unit may write to garrison/config.
	git := t.Git.as("")
	if _, err := git.Commit(ctx, PlatformUnit, ConfigRepo, gitserver.CommitIn{Branch: "main", NewBranch: branch, Message: title, Files: changes}); err != nil {
		return "", gerr(err)
	}
	c, err := git.OpenChange(ctx, PlatformUnit, ConfigRepo, gitserver.ChangeIn{Head: branch, Base: "main", Title: title, Body: strings.TrimSpace(a.Description + "\n\n" + note)})
	if err != nil {
		return "", gerr(err)
	}
	ch := Change{Unit: PlatformUnit, Repo: ConfigRepo, Number: int(c.Number), Title: title, URL: c.URL}
	return fmt.Sprintf("Opened change %s/%s#%d with the blueprint %s. Nothing is changed yet: a root admin must review and merge it; plans follow it after that.\n%s", ch.Unit, ch.Repo, ch.Number, a.Name, t.links(ch)), nil
}

// blueprintOnly says why a pull request on garrison/config from a blueprint
// branch may not be merged: anything outside the folder its branch names.
// "" if it may.
func blueprintOnly(branch string, files []string) string {
	name := strings.TrimPrefix(branch, BlueprintBranch)
	if i := strings.LastIndex(name, "-"); i > 0 {
		name = name[:i]
	}
	for _, f := range files {
		if !strings.HasPrefix(f, blueprints.Dir+"/"+name+"/") {
			return "a blueprint branch changes only " + blueprints.Dir + "/" + name + "/, not " + f
		}
	}
	return ""
}
