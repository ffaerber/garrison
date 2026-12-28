package blueprints

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"garrison/control-plane/internal/stack"
)

// Source is garrison/config as Collect reads it: Dirs and Names are the
// folders and the files in dir, none if it is not there.
type Source interface {
	Dirs(ctx context.Context, dir string) ([]string, error)
	Names(ctx context.Context, dir string) ([]string, error)
	Read(ctx context.Context, path string) (string, error)
}

// Collect reads the files of every blueprint, for Load.
func Collect(ctx context.Context, src Source) (map[string]string, error) {
	files := map[string]string{}
	take := func(dir string) error {
		names, err := src.Names(ctx, dir)
		if err != nil {
			return err
		}
		for _, n := range names {
			if files[dir+"/"+n], err = src.Read(ctx, dir+"/"+n); err != nil {
				return err
			}
		}
		return nil
	}
	if err := take(Dir); err != nil {
		return nil, err
	}
	dirs, err := src.Dirs(ctx, Dir)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if err := take(Dir + "/" + d); err != nil {
			return nil, err
		}
		if err := take(Dir + "/" + d + "/" + stack.Dir); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// AreaLines lists areas for a prompt, one a line.
func AreaLines(areas map[string]string) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(areas)) {
		fmt.Fprintf(&b, "- %s: %s\n", name, strings.TrimSpace(areas[name]))
	}
	return b.String()
}

// Find answers find_blueprints: the blueprints of area, a line each.
func Find(files map[string]string, area string) (string, error) {
	all, areas, _ := Load(files)
	if _, ok := areas[area]; !ok {
		return "", fmt.Errorf("no area %q; they are: %s", area, strings.Join(slices.Sorted(maps.Keys(areas)), ", "))
	}
	var b strings.Builder
	for _, x := range all {
		if slices.Contains(x.Areas, area) && extendedBy(all, x.Name) == "" {
			fmt.Fprintf(&b, "- %s: %s For: %s.\n", x.Name, strings.TrimSpace(x.Gives), strings.Join(x.For, "; "))
		}
	}
	if b.Len() == 0 {
		return "No blueprint in " + area + " yet: nobody has written down how this is done here. " + noneFits, nil
	}
	return b.String() + "\nRead the one that fits with read_blueprint. If none does: " + strings.ToLower(noneFits[:1]) + noneFits[1:], nil
}

const noneFits = "Say that Garrison has no ready plan for this yet, and offer both ways: to try it now, with what you would suggest (well-known software that is maintained, where some fits), not tried here, and what you are not sure of; or to find out first, which looks at what there is, checks it against what Garrison can do, and comes back with a plan. Say which of the two you would take for this wish and why: finding out first where the way is unclear, or trying costs money, time or data. Do nothing before they choose."

// extendedBy is the blueprint of this installation's own made of name, which
// stands in its place; "" if there is none.
func extendedBy(all []Blueprint, name string) string {
	for _, b := range all {
		if b.Extends == name {
			return b.Name
		}
	}
	return ""
}

// Show answers read_blueprint. With build it holds what is needed to set
// it up: the stacks, and the briefs and tests of what is written.
func Show(files map[string]string, name string, build bool) (string, error) {
	all, _, _ := Load(files)
	i := slices.IndexFunc(all, func(b Blueprint) bool { return b.Name == name })
	if i < 0 {
		var names []string
		for _, b := range all {
			names = append(names, b.Name)
		}
		return "", fmt.Errorf("no blueprint %q; they are: %s", name, strings.Join(names, ", "))
	}
	b := all[i]
	var out strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&out, format+"\n", a...) }
	list := func(title string, l []string) {
		if len(l) > 0 {
			line("\n%s:\n- %s", title, strings.Join(l, "\n- "))
		}
	}
	line("Blueprint %s", b.Name)
	if own := extendedBy(all, b.Name); own != "" {
		line("\nHere %s stands in its place, made of this one: read that, unless they ask for this.", own)
	}
	if b.Extends != "" {
		line("\nMade of %s, as this installation wants it.", b.Extends)
	}
	line("\nWhat they get: %s", strings.TrimSpace(b.Gives))
	if b.Unit != "" {
		line("\nThe unit it goes in: %s, unless one of theirs is for this already.", b.Unit)
	}
	line("\nParts:")
	for _, p := range b.Parts {
		what := map[string]string{Ready: p.Software, Written: "written for them by the agents", There: "there already"}[p.Kind]
		line("- %s, %s: %s", p.Name, strings.TrimSpace(p.Place), what)
		for _, o := range p.Or {
			line("  or %s, when %s", o.Software, o.When)
		}
		if !build {
			continue
		}
		if p.How != "" {
			line("  How: %s", strings.TrimSpace(p.How))
		}
		if p.Kind == Written {
			if p.Template != "" {
				line("  Template: %s", p.Template)
			}
			line("  Brief: %s", strings.TrimSpace(p.Brief))
			line("  Tests: %s", strings.Join(p.Tests, "; "))
		}
	}
	if len(b.Ask) > 0 {
		line("\nWhat changes the plan, and what is taken if they leave it open:")
		for _, q := range b.Ask {
			line("- %s Else: %s.", q.Question, strings.TrimSuffix(q.Else, "."))
		}
	}
	list("Needs", b.Needs)
	if len(b.NotYet) > 0 {
		line("\nNot possible yet:")
		for _, g := range b.NotYet {
			line("- %s Instead: %s", g.What, g.Instead)
		}
	}
	list("Done when", b.DoneWhen)
	list("Often wanted next", b.Next)
	if build {
		for _, n := range slices.Sorted(maps.Keys(b.Stacks)) {
			line("\n%s/%s.yaml:\n\n```yaml\n%s\n```", stack.Dir, n, strings.TrimSpace(b.Stacks[n]))
		}
	}
	if !build {
		line("\nIn the plan, name the software with what it does, and say what is not possible yet. After their yes, hand it over with ask_agent to garrison/operator, the task beginning \"Build the blueprint %s\", then what they chose.", b.Name)
	}
	return out.String(), nil
}
