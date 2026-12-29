package stack

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// TransferDir holds a unit's transfer requests in its config repo:
// transfers/<any name>.yaml. Each moves an app to another unit once it is
// merged, and is taken out of the config when it has run (docs/ontology.md,
// Research and development).
const TransferDir = "transfers"

// Transfer asks the deployer to move an app of this unit to another one:
// its repo, its stack with every environment and their data, and the
// routines and secrets named. Both units' admins approve it.
type Transfer struct {
	Repo     string   `yaml:"repo"`     // the app's repo; empty for a stack without one
	Stack    string   `yaml:"stack"`    // config/stacks/<stack>.yaml; empty for a repo alone
	To       string   `yaml:"to"`       // the unit it goes to, which exists already
	Routines []string `yaml:"routines"` // names in routines.yaml that go along
	Secrets  []string `yaml:"secrets"`  // names in secrets/ that go along, encrypted again for the new unit
}

// unitName is a unit's name, as units are named.
var unitName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// secretName is a secret's name (secrets.Name).
var secretName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ParseTransfer reads a transfer request of the unit from and checks its
// fields; whether the repo, stack, routines, secrets and unit exist is for
// the caller.
func ParseTransfer(data []byte, from string) (*Transfer, error) {
	var t Transfer
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("not a transfer: %w", err)
	}
	var why []error
	if t.Stack != "" {
		t.Stack = OwnName(t.Stack)
	}
	switch {
	case t.Repo == "" && t.Stack == "":
		why = append(why, errors.New("repo or stack must name what goes"))
	case t.Repo != "" && !fileName.MatchString(t.Repo):
		why = append(why, fmt.Errorf("repo %q is not a repo of this unit", t.Repo))
	case t.Repo == "config":
		why = append(why, errors.New("the config repo stays with its unit"))
	case t.Stack != "" && !fileName.MatchString(t.Stack):
		why = append(why, errors.New("stack must name a stack of this unit, as in stacks/<stack>.yaml"))
	}
	switch {
	case !unitName.MatchString(t.To):
		why = append(why, errors.New("to must name a unit"))
	case t.To == from:
		why = append(why, fmt.Errorf("to is %s itself", from))
	case t.To == "garrison":
		why = append(why, errors.New("garrison holds the platform, not apps"))
	}
	for _, r := range t.Routines {
		if r == "" {
			why = append(why, errors.New("routines lists names of routines.yaml"))
		}
	}
	for _, s := range t.Secrets {
		if !secretName.MatchString(s) {
			why = append(why, fmt.Errorf("secrets: %q is not a secret's name", s))
		}
	}
	return &t, errors.Join(why...)
}

// Named is what the repo or stack name is called in the unit it goes to:
// the same, but web where it would have that unit's own name (PartName), as
// a topic has that became a project of its own.
func (t *Transfer) Named(name string) string {
	if name == t.To {
		return WebApp
	}
	return name
}

// What says what a transfer moves, for messages: "the repo x, the stack y,
// 2 routines and 1 secret".
func (t *Transfer) What() string {
	var parts []string
	if t.Repo != "" {
		parts = append(parts, "the repo "+t.Repo)
	}
	if t.Stack != "" {
		parts = append(parts, "the stack "+t.Stack)
	}
	if n := len(t.Routines); n > 0 {
		parts = append(parts, plural(n, "routine"))
	}
	if n := len(t.Secrets); n > 0 {
		parts = append(parts, plural(n, "secret"))
	}
	switch len(parts) {
	case 1:
		return parts[0]
	default:
		out := parts[0]
		for _, p := range parts[1 : len(parts)-1] {
			out += ", " + p
		}
		return out + " and " + parts[len(parts)-1]
	}
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// RoutineNames are the names of the routines in a routines.yaml.
func RoutineNames(data []byte) []string {
	var list []struct {
		Name string `yaml:"name"`
	}
	yaml.Unmarshal(data, &list)
	var out []string
	for _, r := range list {
		out = append(out, r.Name)
	}
	return out
}

// SplitRoutines splits a routines.yaml into the entries named (taken) and
// the rest (kept), each again a routines.yaml with its entries as they
// were written; "" for none. ok is false when it is not a list.
func SplitRoutines(data []byte, names []string) (taken, kept string, ok bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "", "", false
	}
	if len(doc.Content) == 0 {
		return "", "", len(names) == 0
	}
	list := doc.Content[0]
	if list.Kind != yaml.SequenceNode {
		return "", "", false
	}
	var in, out []*yaml.Node
	for _, entry := range list.Content {
		var r struct {
			Name string `yaml:"name"`
		}
		entry.Decode(&r)
		if r.Name != "" && slicesContains(names, r.Name) {
			in = append(in, entry)
		} else {
			out = append(out, entry)
		}
	}
	return encodeList(list, in), encodeList(list, out), true
}

// AppendRoutines adds the entries of a routines.yaml (more) to another
// (data), which may be empty.
func AppendRoutines(data []byte, more string) (string, bool) {
	var doc, add yaml.Node
	if yaml.Unmarshal([]byte(more), &add) != nil || (len(add.Content) > 0 && add.Content[0].Kind != yaml.SequenceNode) {
		return "", false
	}
	if yaml.Unmarshal(data, &doc) != nil || (len(doc.Content) > 0 && doc.Content[0].Kind != yaml.SequenceNode) {
		return "", false
	}
	var entries []*yaml.Node
	if len(doc.Content) > 0 {
		entries = doc.Content[0].Content
	}
	if len(add.Content) > 0 {
		entries = append(entries, add.Content[0].Content...)
	}
	list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	if len(doc.Content) > 0 {
		list = doc.Content[0]
	}
	return encodeList(list, entries), true
}

func encodeList(like *yaml.Node, entries []*yaml.Node) string {
	if len(entries) == 0 {
		return ""
	}
	n := *like
	n.Content = entries
	n.Style = 0
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	enc.Encode(&n)
	enc.Close()
	return b.String()
}

func slicesContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Capital is s with its first letter a capital, for the start of a sentence.
func Capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
