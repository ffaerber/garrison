package gateway

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/blueprints"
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
