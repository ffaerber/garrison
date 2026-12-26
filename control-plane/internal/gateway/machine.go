package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
)

// machineProblem is what is wrong with garrison's machines/system.yaml at
// ref, the version of Talos the machine is to run; "" if nothing, or if
// there is none.
func (g *Git) machineProblem(ctx context.Context, ref string) (string, error) {
	data, err := (configFiles{g: g, ns: PlatformUnit, ref: ref}).Read(ctx, stack.MachineSystemFile)
	if errors.Is(err, agents.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := stack.ParseMachineSystem([]byte(data)); err != nil {
		return stack.MachineSystemFile + ": " + err.Error(), nil
	}
	return "", nil
}

// ProposeMachineSystem proposes, as the root admin as, that the machine runs
// the version of Talos, from at on. What its image has besides Talos stays.
func (g *Git) ProposeMachineSystem(ctx context.Context, as, version string, at time.Time) (int, error) {
	if admin, err := g.IsAdmin(ctx, as); err != nil {
		return 0, err
	} else if !admin {
		return 0, fmt.Errorf("%w: only root admins update the machine", ErrForbidden)
	}
	text := "# The machine's own system (docs/talos.md, \"Updating Talos\").\n" +
		"talos: " + version + "\nat: " + at.UTC().Format(time.RFC3339) + "\n"
	if _, err := stack.ParseMachineSystem([]byte(text)); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	old, err := (configFiles{g: g, ns: PlatformUnit, ref: "main"}).Read(ctx, stack.MachineSystemFile)
	if err != nil && !errors.Is(err, agents.ErrNotExist) {
		return 0, err
	}
	if m, err := stack.ParseMachineSystem([]byte(old)); err == nil && m.Schematic != "" {
		text += "schematic: " + m.Schematic + "\n"
	}
	c, err := g.ProposeAs(ctx, as, PlatformUnit, ConfigRepo, map[string]string{stack.MachineSystemFile: text},
		"Update the machine to Talos "+version,
		"Merged, the machine installs Talos "+version+" from "+at.UTC().Format("2006-01-02 15:04")+" UTC on and restarts. Garrison and every app are away for a minute or two, and agents that work then stop. "+
			"If the new version does not start, or not everything runs on it that ran before, the machine goes back to the version it has now by itself.", "", "")
	return c.Number, err
}
