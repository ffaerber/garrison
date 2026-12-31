// Package blueprints reads how wishes are fulfilled in Garrison: the
// folders blueprints/<name>/ of garrison/config, each with blueprint.yaml
// and the stacks of its ready parts (docs/blueprints.md).
package blueprints

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"garrison/control-plane/internal/stack"
	"garrison/templates"

	"gopkg.in/yaml.v3"
)

const (
	// Dir holds the blueprints in garrison/config, a folder each.
	Dir = "blueprints"
	// AreasFile lists the areas they are sorted into.
	AreasFile = Dir + "/areas.yaml"
	// File is the blueprint in its folder.
	File = "blueprint.yaml"
	// maxText is how long one text of a blueprint may be: agents read the
	// whole of it.
	maxText = 800
	// MaxQuestions is how many questions a blueprint may ask.
	MaxQuestions = 3
)

// The kinds of a part.
const (
	Ready   = "ready"   // published software, with its stack
	Written = "written" // the agents write it, from a brief and tests
	There   = "there"   // Garrison or the unit has it already
)

// Blueprint is how one kind of wish is fulfilled.
type Blueprint struct {
	Name string `yaml:"-"`
	// Extends names another blueprint this one is made of: what is said
	// here takes the place of what that one says, a part by its name, and
	// Without leaves parts of it out.
	Extends  string     `yaml:"extends"`
	Without  []string   `yaml:"without"`
	Areas    []string   `yaml:"areas"` // where someone may look for it
	For      []string   `yaml:"for"`   // the wishes, in people's words
	Gives    string     `yaml:"gives"` // what the person can then do
	Unit     string     `yaml:"unit"`  // the unit it goes in; empty: the one it serves
	Parts    []Part     `yaml:"parts"`
	Ask      []Question `yaml:"ask"`
	Needs    []string   `yaml:"needs"`
	NotYet   []Gap      `yaml:"not_yet"`
	DoneWhen []string   `yaml:"done_when"`
	Next     []string   `yaml:"next"`
	// Stacks are the files of its ready parts, by name.
	Stacks map[string]string `yaml:"-"`
}

// Part fills a place in a blueprint; another can take it.
type Part struct {
	Name     string        `yaml:"name"`
	Place    string        `yaml:"place"`
	Kind     string        `yaml:"kind"`
	Software string        `yaml:"software"` // Ready
	Stack    string        `yaml:"stack"`    // Ready: a file of the folder's stacks/
	Template string        `yaml:"template"` // Written: the app template it starts from
	Brief    string        `yaml:"brief"`    // Written
	Tests    []string      `yaml:"tests"`    // Written
	How      string        `yaml:"how"`
	Or       []Alternative `yaml:"or"`
}

// Alternative is other software for a part's place.
type Alternative struct {
	Software string `yaml:"software"`
	When     string `yaml:"when"`
}

// Question changes the plan; Else is taken when it stays open.
type Question struct {
	Question string `yaml:"question"`
	Else     string `yaml:"else"`
}

// Gap is what Garrison cannot do yet, and the way round it.
type Gap struct {
	What    string `yaml:"what"`
	Instead string `yaml:"instead"`
}

var label = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidName tells whether name can be a blueprint's.
func ValidName(name string) bool { return label.MatchString(name) }

// decode reads one YAML document into out, refusing keys it does not know.
func decode(data []byte, out any) error {
	d := yaml.NewDecoder(strings.NewReader(string(data)))
	d.KnownFields(true)
	if err := d.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		// { else: files, added by hand }: the text ended at its comma.
		if strings.Contains(err.Error(), "not found in type") && strings.Contains(string(data), "{") {
			return fmt.Errorf("%w (between { and }, a text with a comma stands in quotes)", err)
		}
		return err
	}
	return nil
}

// ParseAreas reads areas.yaml: each area with what it is about.
func ParseAreas(data []byte) (map[string]string, error) {
	var out map[string]string
	if err := decode(data, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("it lists no areas")
	}
	for _, name := range slices.Sorted(maps.Keys(out)) {
		if !label.MatchString(name) {
			return nil, fmt.Errorf("area %q must be lowercase letters, digits and dashes", name)
		}
		if t := strings.TrimSpace(out[name]); t == "" || len(t) > 200 {
			return nil, fmt.Errorf("area %s needs a line on what it is about, at most 200 characters", name)
		}
	}
	return out, nil
}

// Parse reads the blueprint name from its file. What needs the other files
// (its areas, its stacks) Load checks.
// One that extends another need not be whole; Load checks it as it is then.
func Parse(name string, data []byte) (Blueprint, error) {
	var b Blueprint
	if !label.MatchString(name) {
		return b, errors.New("the folder name must be lowercase letters, digits and dashes, at most 40")
	}
	if err := decode(data, &b); err != nil {
		return Blueprint{}, err
	}
	b.Name = name
	if b.Extends == name {
		return Blueprint{}, errors.New("it extends itself")
	}
	if b.Extends == "" && len(b.Without) > 0 {
		return Blueprint{}, errors.New("without leaves out parts of the blueprint it extends, and it extends none")
	}
	if err := b.check(b.Extends == ""); err != nil {
		return Blueprint{}, err
	}
	return b, nil
}

// over is b with what it leaves to base, the one it extends.
func (b Blueprint) over(base Blueprint) (Blueprint, error) {
	pick := func(own, from []string) []string {
		if len(own) > 0 {
			return own
		}
		return from
	}
	b.Areas, b.For, b.Needs = pick(b.Areas, base.Areas), pick(b.For, base.For), pick(b.Needs, base.Needs)
	b.DoneWhen, b.Next = pick(b.DoneWhen, base.DoneWhen), pick(b.Next, base.Next)
	if b.Gives == "" {
		b.Gives = base.Gives
	}
	if b.Unit == "" {
		b.Unit = base.Unit
	}
	if len(b.Ask) == 0 {
		b.Ask = base.Ask
	}
	if len(b.NotYet) == 0 {
		b.NotYet = base.NotYet
	}
	for _, w := range b.Without {
		if !slices.ContainsFunc(base.Parts, func(p Part) bool { return p.Name == w }) {
			return Blueprint{}, fmt.Errorf("without: %s has no part %s", base.Name, w)
		}
	}
	own := b.Parts
	b.Parts = nil
	for _, p := range base.Parts {
		if slices.Contains(b.Without, p.Name) {
			continue
		}
		if i := slices.IndexFunc(own, func(q Part) bool { return q.Name == p.Name }); i >= 0 {
			p = own[i]
			own = slices.Delete(slices.Clone(own), i, i+1)
		}
		b.Parts = append(b.Parts, p)
	}
	b.Parts = append(b.Parts, own...)
	return b, b.check(true)
}

// check says what is wrong with b; whole: that nothing is missing either.
func (b Blueprint) check(whole bool) error {
	var errs []error
	fail := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	// text checks one text that must be there.
	text := func(at, s string) {
		if t := strings.TrimSpace(s); t == "" {
			fail("%s is needed", at)
		} else if len(t) > maxText {
			fail("%s is longer than %d characters", at, maxText)
		}
	}
	// list checks a list's texts; needed: that there is one.
	list := func(at string, l []string, needed bool) {
		if needed && len(l) == 0 {
			fail("%s is needed", at)
		}
		for i, s := range l {
			text(fmt.Sprintf("%s[%d]", at, i), s)
		}
	}
	list("areas", b.Areas, whole)
	list("for", b.For, whole)
	if whole || b.Gives != "" {
		text("gives", b.Gives)
	}
	if b.Unit != "" && !label.MatchString(b.Unit) {
		fail("unit %q is not a unit's name", b.Unit)
	}
	if whole && len(b.Parts) == 0 {
		fail("parts is needed")
	}
	seen := map[string]bool{}
	for i, p := range b.Parts {
		at := fmt.Sprintf("parts[%d]", i)
		if !label.MatchString(p.Name) {
			fail("%s: name %q must be lowercase letters, digits and dashes", at, p.Name)
		} else {
			at = "part " + p.Name
			if seen[p.Name] {
				fail("%s is there twice", at)
			}
			seen[p.Name] = true
		}
		text(at+": place", p.Place)
		if len(p.How) > maxText {
			fail("%s: how is longer than %d characters", at, maxText)
		}
		if p.Kind != Ready && (p.Software != "" || p.Stack != "") {
			fail("%s: software and stack are for a part that is %s", at, Ready)
		}
		if p.Kind != Written && (p.Template != "" || p.Brief != "" || len(p.Tests) > 0) {
			fail("%s: template, brief and tests are for a part that is %s", at, Written)
		}
		switch p.Kind {
		case Ready:
			text(at+": software", p.Software)
			if !label.MatchString(p.Stack) {
				fail("%s: stack names its file in stacks/, without .yaml", at)
			}
		case Written:
			text(at+": brief", p.Brief)
			list(at+": tests", p.Tests, true)
			if p.Template != "" && !slices.Contains(templates.Apps(), p.Template) {
				fail("%s: there is no app template %q; they are: %s", at, p.Template, strings.Join(templates.Apps(), ", "))
			}
		case There:
			text(at+": how", p.How)
		default:
			fail("%s: kind must be %s, %s or %s", at, Ready, Written, There)
		}
		for j, o := range p.Or {
			text(fmt.Sprintf("%s: or[%d].software", at, j), o.Software)
			text(fmt.Sprintf("%s: or[%d].when", at, j), o.When)
		}
	}
	if len(b.Ask) > MaxQuestions {
		fail("ask has more than %d questions: ask only what changes the plan", MaxQuestions)
	}
	for i, q := range b.Ask {
		text(fmt.Sprintf("ask[%d].question", i), q.Question)
		text(fmt.Sprintf("ask[%d].else", i), q.Else)
	}
	list("needs", b.Needs, false)
	for i, g := range b.NotYet {
		text(fmt.Sprintf("not_yet[%d].what", i), g.What)
		text(fmt.Sprintf("not_yet[%d].instead", i), g.Instead)
	}
	list("done_when", b.DoneWhen, whole)
	list("next", b.Next, false)
	return errors.Join(errs...)
}

// CheckFile checks one file of garrison/config below blueprints/ on its
// own; nil for one that is none of Garrison's.
func CheckFile(p string, data []byte) error {
	if p == AreasFile {
		_, err := ParseAreas(data)
		return err
	}
	parts := strings.Split(p, "/")
	switch {
	case parts[0] != Dir:
	case len(parts) == 3 && parts[2] == File:
		_, err := Parse(parts[1], data)
		return err
	case len(parts) == 4 && parts[2] == stack.Dir && path.Ext(p) == ".yaml":
		return checkStack(strings.TrimSuffix(parts[3], ".yaml"), data)
	}
	return nil
}

// checkStack checks a ready part's stack as the deployer would in a unit.
func checkStack(name string, data []byte) error {
	_, err := stack.ParseIn(data, "blueprint", name)
	return err
}

// Load reads the blueprints among files, garrison/config's by their path,
// in the order of their names, and the areas. One that is wrong is left
// out and named in problems.
func Load(files map[string]string) (all []Blueprint, areas map[string]string, problems []string) {
	if raw, ok := files[AreasFile]; ok {
		var err error
		if areas, err = ParseAreas([]byte(raw)); err != nil {
			problems = append(problems, AreasFile+": "+err.Error())
		}
	}
	// Each as its file has it first: one may extend another.
	parsed := map[string]Blueprint{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		dir, base := path.Split(p)
		dir = strings.TrimSuffix(dir, "/")
		if base != File || path.Dir(dir) != Dir {
			continue
		}
		b, err := Parse(path.Base(dir), []byte(files[p]))
		if err != nil {
			problems = append(problems, p+": "+err.Error())
			continue
		}
		parsed[b.Name] = b
	}
	for _, name := range slices.Sorted(maps.Keys(parsed)) {
		b := parsed[name]
		dir := Dir + "/" + name
		p := dir + "/" + File
		from := dir // where a stack not in its own folder is
		if b.Extends != "" {
			base, ok := parsed[b.Extends]
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: extends: there is no blueprint %q without a mistake", p, b.Extends))
				continue
			case base.Extends != "":
				problems = append(problems, fmt.Sprintf("%s: extends: %s extends %s itself; extend that one", p, b.Extends, base.Extends))
				continue
			}
			var err error
			if b, err = b.over(base); err != nil {
				problems = append(problems, p+": "+err.Error())
				continue
			}
			from = Dir + "/" + base.Name
		}
		var why []string
		for _, a := range b.Areas {
			if _, ok := areas[a]; !ok {
				why = append(why, fmt.Sprintf("area %q is not in %s", a, AreasFile))
			}
		}
		b.Stacks = map[string]string{}
		for _, part := range b.Parts {
			if part.Kind != Ready {
				continue
			}
			at := dir + "/" + stack.Dir + "/" + part.Stack + ".yaml"
			raw, ok := files[at]
			if !ok {
				raw, ok = files[from+"/"+stack.Dir+"/"+part.Stack+".yaml"]
			}
			if !ok {
				why = append(why, fmt.Sprintf("part %s: there is no %s", part.Name, at))
				continue
			}
			if err := checkStack(part.Stack, []byte(raw)); err != nil {
				why = append(why, fmt.Sprintf("part %s: %v", part.Name, err))
				continue
			}
			b.Stacks[part.Stack] = raw
		}
		if len(why) > 0 {
			problems = append(problems, p+": "+strings.Join(why, "; "))
			continue
		}
		all = append(all, b)
	}
	return all, areas, problems
}
