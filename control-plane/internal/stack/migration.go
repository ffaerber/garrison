package stack

import (
	"bytes"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// MigrationDir holds a unit's migrations in its config repo:
// migrations/<name>.yaml. A migration is a change of several steps that
// must run in order (docs/storage.md, Migrations): e.g. moving an
// environment to the machine of a share, then deploying the stack that
// mounts it, which on its own the deployer would refuse.
const MigrationDir = "migrations"

// MaxSteps is how many steps a migration may have.
const MaxSteps = 10

// Migration is the steps the deployer runs in order, stopping at the
// first that fails.
type Migration struct {
	Steps []Step `yaml:"steps"`
}

// Step is one step of a migration: one of Move, Apply and Run.
type Step struct {
	// Run runs a script once in an environment, e.g. to change its data,
	// after a snapshot; the deployer remembers that it ran.
	Run *Run `yaml:"run,omitempty"`
	// Move moves an environment's own data to another machine, as a
	// moves/ request does, leaving out the shares its stack mounts.
	Move *Move `yaml:"move,omitempty"`
	// Apply deploys an environment of a stack as stacks/<stack>.yaml has
	// it on main; until then the deployer holds that stack back.
	Apply *Apply `yaml:"apply,omitempty"`
}

// Run is a job run once in an environment of a stack, as deployed: its
// service's image is that environment's.
type Run struct {
	Stack       string `yaml:"stack"`
	Environment string `yaml:"environment"` // main if empty
	Job         `yaml:",inline"`
}

// Apply names an environment of a stack to deploy.
type Apply struct {
	Stack       string `yaml:"stack"`
	Environment string `yaml:"environment"` // main if empty
}

// ParseMigration reads a migration and checks its steps; whether the
// stacks, environments and machines exist is for the caller.
func ParseMigration(data []byte) (*Migration, error) {
	var m Migration
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("not a migration: %w", err)
	}
	var why []error
	switch {
	case len(m.Steps) == 0:
		why = append(why, errors.New("a migration needs steps"))
	case len(m.Steps) > MaxSteps:
		why = append(why, fmt.Errorf("a migration has at most %d steps", MaxSteps))
	}
	for i := range m.Steps {
		st := &m.Steps[i]
		at := fmt.Sprintf("steps[%d]", i)
		switch {
		case btoi(st.Move != nil)+btoi(st.Apply != nil)+btoi(st.Run != nil) != 1:
			why = append(why, fmt.Errorf("%s: one of move, apply and run", at))
		case st.Run != nil:
			if st.Run.Environment == "" {
				st.Run.Environment = MainEnvironment
			}
			st.Run.Stack = OwnName(st.Run.Stack)
			if !fileName.MatchString(st.Run.Stack) || !fileName.MatchString(st.Run.Environment) {
				why = append(why, fmt.Errorf("%s: run needs a stack of this unit, and an environment", at))
			}
			if st.Run.When != "" {
				why = append(why, fmt.Errorf("%s: run takes no when: it runs as its step", at))
			}
			if len(st.Run.Command) == 0 || (st.Run.Service == "") == (st.Run.Image == "") {
				why = append(why, fmt.Errorf("%s: run needs a command, and one of service and image", at))
			}
		case st.Move != nil:
			if st.Move.Environment == "" {
				st.Move.Environment = MainEnvironment
			}
			st.Move.Stack = OwnName(st.Move.Stack)
			if !fileName.MatchString(st.Move.Stack) || !fileName.MatchString(st.Move.Environment) || !nodeName.MatchString(st.Move.To) {
				why = append(why, fmt.Errorf("%s: move needs a stack of this unit, an environment and to: a machine", at))
			}
		default:
			if st.Apply.Environment == "" {
				st.Apply.Environment = MainEnvironment
			}
			st.Apply.Stack = OwnName(st.Apply.Stack)
			if !fileName.MatchString(st.Apply.Stack) || !fileName.MatchString(st.Apply.Environment) {
				why = append(why, fmt.Errorf("%s: apply needs a stack of this unit, and an environment", at))
			}
		}
	}
	return &m, errors.Join(why...)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Applies are the environments a migration deploys, as "<stack>/<env>".
func (m *Migration) Applies() []string {
	var out []string
	for _, st := range m.Steps {
		if st.Apply != nil {
			out = append(out, st.Apply.Stack+"/"+st.Apply.Environment)
		}
	}
	return out
}

// MovedTo is the machine the steps before step i last move the
// environment of stack to; "" if none moves it.
func (m *Migration) MovedTo(i int, stack, env string) string {
	to := ""
	for _, st := range m.Steps[:i] {
		if st.Move != nil && st.Move.Stack == stack && st.Move.Environment == env {
			to = st.Move.To
		}
	}
	return to
}

// WithoutShares is a copy of s that mounts none of its unit's shares: the
// environment as a move takes it, its own data only.
func WithoutShares(s *Stack) *Stack {
	c := *s
	c.Services = make(map[string]Service, len(s.Services))
	for name, svc := range s.Services {
		vols := make(map[string]Volume, len(svc.Volumes))
		for v, vol := range svc.Volumes {
			if vol.Share == "" {
				vols[v] = vol
			}
		}
		svc.Volumes = vols
		c.Services[name] = svc
	}
	return &c
}
