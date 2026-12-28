package stack

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"

	"gopkg.in/yaml.v3"
)

// RenameDir holds garrison/config's requests to rename a machine:
// machines/renames/<any name>.yaml, which a root admin approves. Each is
// carried out once it is merged; one whose machine has the new name
// already is done (docs/nodes.md, "Names").
const RenameDir = "machines/renames"

// Rename asks for the machine From to be called To: its host name, and the
// name Garrison knows it by. The apps whose data it holds stop for a
// minute or two meanwhile; on the main machine, the whole platform does.
type Rename struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// MachineName is what may name a machine: a host name of lowercase
// letters, digits and hyphens, starting with a letter, at most 63 long
// (installer/talos/install.sh, name_ok).
var MachineName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseRename reads a rename request and checks its names; whether the
// machine exists, and the new name is free, is for the caller.
func ParseRename(data []byte) (*Rename, error) {
	var r Rename
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("not a rename: %w", err)
	}
	var why []error
	if !nodeName.MatchString(r.From) {
		why = append(why, fmt.Errorf("from must name a machine, as the Storage page lists them"))
	}
	if !MachineName.MatchString(r.To) {
		why = append(why, fmt.Errorf("to %q is not a machine's name: lowercase letters, digits and hyphens, starting with a letter, at most 63 long", r.To))
	}
	if r.From == r.To && r.From != "" {
		why = append(why, fmt.Errorf("from and to are the same name"))
	}
	return &r, errors.Join(why...)
}
