package stack

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"
)

// MachineSystemFile is garrison/config's word on the machine's own system,
// where that is Talos (docs/talos.md, "Updating Talos"): a root admin
// approves it, and the deployer brings the machine to it.
const MachineSystemFile = "machines/system.yaml"

// MachineSystem is the version of Talos the machine is to run.
type MachineSystem struct {
	Talos string `yaml:"talos"` // v1.15.1
	// At is the earliest moment of the update, as everything stops for a
	// minute or two; without it, at once.
	At time.Time `yaml:"at,omitempty"`
	// Schematic names what the image has besides Talos, by the Image
	// Factory's ID; the one the machine runs if empty.
	Schematic string `yaml:"schematic,omitempty"`
}

var (
	talosVersion   = regexp.MustCompile(`^v[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
	talosSchematic = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseMachineSystem reads MachineSystemFile and checks it; whether that
// version exists, and can follow the one that runs, is for the caller.
func ParseMachineSystem(data []byte) (*MachineSystem, error) {
	var m MachineSystem
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("not a machine's system: %w", err)
	}
	var why []error
	if !talosVersion.MatchString(m.Talos) {
		why = append(why, fmt.Errorf("talos %q is not a released version, like v1.15.1", m.Talos))
	}
	if m.Schematic != "" && !talosSchematic.MatchString(m.Schematic) {
		why = append(why, errors.New("schematic is not an ID of Talos's Image Factory: 64 hexadecimal digits"))
	}
	return &m, errors.Join(why...)
}
