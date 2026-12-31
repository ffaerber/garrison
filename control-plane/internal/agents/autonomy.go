package agents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

// Human in the loop, per unit: who decides on its changes, its people or
// its agents. A unit's config says so in autonomy.yaml. A new unit starts
// with the agents deciding (templates/unit-config), so they build it
// without waiting for anyone; a unit without the file (made before)
// keeps people deciding. With decide: agents, its agents merge their own
// changes to the unit's code and config once the checks pass, and its
// people's ordinary changes need no approval either; what PeopleDecide
// names stays with people always. Turning the human back on is one click
// for any admin of the unit, at once; turning it off again is a change
// people approve.

// AutonomyFile is a unit's switch, in its config.
const AutonomyFile = "autonomy.yaml"

// Who decides.
const (
	DecidePeople = "people"
	DecideAgents = "agents"
)

// Autonomy is autonomy.yaml.
type Autonomy struct {
	Decide string `yaml:"decide"` // people (default) or agents
}

// Agents tells whether the unit's agents decide.
func (a Autonomy) Agents() bool { return a.Decide == DecideAgents }

// ParseAutonomy reads autonomy.yaml; an empty file means people decide.
func ParseAutonomy(data []byte) (Autonomy, error) {
	var a Autonomy
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&a); err != nil && !errors.Is(err, io.EOF) {
		return Autonomy{}, fmt.Errorf("%s: %w", AutonomyFile, err)
	}
	switch a.Decide {
	case "":
		a.Decide = DecidePeople
	case DecidePeople, DecideAgents:
	default:
		return Autonomy{}, fmt.Errorf("%s: decide is people or agents, not %q", AutonomyFile, a.Decide)
	}
	return a, nil
}

// ReadAutonomy reads a unit's switch from its config files; people decide
// when there is none, or when it cannot be read as one.
func ReadAutonomy(ctx context.Context, f Files) (Autonomy, error) {
	data, err := f.Read(ctx, AutonomyFile)
	if errors.Is(err, ErrNotExist) {
		return Autonomy{Decide: DecidePeople}, nil
	}
	if err != nil {
		return Autonomy{}, err
	}
	a, err := ParseAutonomy([]byte(data))
	if err != nil {
		return Autonomy{Decide: DecidePeople}, nil
	}
	return a, nil
}

// AutonomyText is autonomy.yaml saying who decides.
func AutonomyText(decide string) string {
	return "# Human in the loop. Off (decide: agents): the agents merge their own\n" +
		"# changes to this unit's code and config once the checks pass. On\n" +
		"# (decide: people): every change waits for a person's approval. Members,\n" +
		"# this file, restores, moves, transfers, secrets and opening an app to the\n" +
		"# public always wait for a person.\n" +
		"decide: " + decide + "\n"
}

// PeopleDecide tells, for a file of a unit's config, why its changes stay
// with people even where agents decide; "" if agents may merge them. A stack
// that opens an app to the public waits too, by what it says and not by its
// name: the gateway compares it with main (stack.Openings).
func PeopleDecide(file string) string {
	file = strings.TrimPrefix(path.Clean("/"+file), "/")
	switch {
	case file == "members.yaml":
		return "who is in the unit"
	case file == AutonomyFile:
		return "who decides"
	case file == "domains.yaml":
		return "which domains lead to its apps"
	case file == ".sops.yaml" || strings.HasPrefix(file, "secrets/"):
		return "its secrets"
	case file == "storage/pools.yaml":
		return "what erases disks"
	case strings.HasPrefix(file, "restores/") || strings.HasPrefix(file, "moves/") ||
		strings.HasPrefix(file, "migrations/") || strings.HasPrefix(file, "transfers/") ||
		strings.HasPrefix(file, "machines/"):
		return "what stops apps or moves their data"
	}
	return ""
}
