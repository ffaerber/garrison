package blueprints

import (
	"regexp"
	"strings"
	"testing"

	"garrison/control-plane/internal/stack"
	"garrison/templates"
)

// The blueprints Garrison brings are whole: each in an area, with its
// stacks, whose images have a fixed version.
func TestGarrisonsBlueprintsAreWhole(t *testing.T) {
	all, areas, problems := Load(templates.Files(templates.Platform))
	if len(problems) > 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
	if len(all) < 2 || len(areas) == 0 {
		t.Fatalf("%d blueprints, %d areas", len(all), len(areas))
	}
	fixed := regexp.MustCompile(`:[^:/]*\d[^:/]*$`)
	for _, b := range all {
		for name, raw := range b.Stacks {
			s, err := stack.ParseIn([]byte(raw), "lab", name)
			if err != nil {
				t.Errorf("%s: %v", b.Name, err)
				continue
			}
			for svc, x := range s.Services {
				if x.Image != "" && !strings.HasPrefix(x.Image, "{{registry}}/garrison/") && !fixed.MatchString(x.Image) {
					t.Errorf("%s: %s of %s has no fixed version: %s", b.Name, svc, name, x.Image)
				}
			}
		}
	}
}

const good = `areas: [media]
for: [watch films]
gives: Films on the TV.
parts:
  - {name: server, place: plays them, kind: ready, software: Player, stack: player}
done_when: [a film plays]
`

const player = "entrypoint: web\nservices:\n  web: {image: \"player:1.2\", port: 80}\nenvironments:\n  main: {private: true}\n"

// What is wrong with a blueprint is said, and it is left out.
func TestWrongBlueprintsAreNamed(t *testing.T) {
	files := func(edit func(map[string]string)) map[string]string {
		f := map[string]string{AreasFile: "media: films\n", Dir + "/films/" + File: good, Dir + "/films/stacks/player.yaml": player}
		edit(f)
		return f
	}
	if all, _, problems := Load(files(func(map[string]string) {})); len(all) != 1 || len(problems) != 0 || all[0].Stacks["player"] != player {
		t.Fatalf("%+v %q", all, problems)
	}
	at := Dir + "/films/" + File
	change := func(old, new string) func(map[string]string) {
		return func(f map[string]string) { f[at] = strings.Replace(good, old, new, 1) }
	}
	for name, c := range map[string]struct {
		edit func(map[string]string)
		want string
	}{
		"an area nobody listed":  {change("areas: [media]", "areas: [cinema]"), `area "cinema" is not in`},
		"a stack that is not":    {func(f map[string]string) { delete(f, Dir+"/films/stacks/player.yaml") }, "there is no blueprints/films/stacks/player.yaml"},
		"a stack that is wrong":  {func(f map[string]string) { f[Dir+"/films/stacks/player.yaml"] = "entrypoint: web\n" }, "part server"},
		"an unknown key":         {change("gives:", "gifts:"), "gifts"},
		"no wishes":              {change("for: [watch films]", "for: []"), "for is needed"},
		"no sign that it works":  {change("done_when: [a film plays]", ""), "done_when is needed"},
		"a kind there is not":    {change("kind: ready", "kind: bought"), "kind must be"},
		"code without its tests": {change("kind: ready, software: Player, stack: player", "kind: written, brief: a page"), "tests is needed"},
		"a template there is not": {change("kind: ready, software: Player, stack: player", "kind: written, brief: a page, template: cobol, tests: [it opens]"),
			`no app template "cobol"`},
		"a brief for ready software": {change("stack: player", "stack: player, brief: a page"), "are for a part that is written"},
		"too many questions": {change("done_when:", "ask: ["+strings.Repeat("{question: q, else: e}, ", MaxQuestions+1)+"]\ndone_when:"),
			"more than 3 questions"},
	} {
		all, _, problems := Load(files(c.edit))
		if len(all) != 0 || !strings.Contains(strings.Join(problems, "\n"), c.want) {
			t.Errorf("%s: %d kept, problems %q, want %q", name, len(all), problems, c.want)
		}
	}
}

// One's own blueprint holds only what differs from the one it extends, and
// stands in its place.
func TestExtends(t *testing.T) {
	base := Dir + "/films/"
	files := map[string]string{AreasFile: "media: films\n", base + File: good, base + "stacks/player.yaml": player}
	own := func(content string) ([]Blueprint, string) {
		f := map[string]string{Dir + "/ours/" + File: content, Dir + "/ours/stacks/other.yaml": strings.Replace(player, "player:1.2", "other:3.4", 1)}
		for p, c := range files {
			f[p] = c
		}
		all, _, problems := Load(f)
		if len(problems) == 0 {
			if got, err := Find(f, "media"); err != nil || strings.Contains(got, "- films:") || !strings.Contains(got, "- ours:") {
				t.Errorf("find: %q %v", got, err)
			}
			if got, _ := Show(f, "films", false); !strings.Contains(got, "ours stands in its place") {
				t.Errorf("show: %q", got)
			}
		}
		return all, strings.Join(problems, "; ")
	}
	all, problems := own("extends: films\nparts:\n  - {name: server, place: plays them, kind: ready, software: Other, stack: other}\n  - {name: disc, place: a shelf, kind: there, how: on the wall}\n")
	if problems != "" || len(all) != 2 {
		t.Fatalf("%d, %s", len(all), problems)
	}
	b := all[1]
	if b.Name != "ours" || b.Gives != "Films on the TV." || len(b.Parts) != 2 || b.Parts[0].Software != "Other" || !strings.Contains(b.Stacks["other"], "other:3.4") {
		t.Errorf("%+v", b)
	}
	// What it does not change, its stack included, is the other's.
	if all, problems = own("extends: films\ngives: Films, in the garden.\n"); problems != "" || all[1].Stacks["player"] != player || all[1].Gives != "Films, in the garden." {
		t.Errorf("%s %+v", problems, all)
	}
	for content, want := range map[string]string{
		"extends: opera\n":                    "there is no blueprint \"opera\"",
		"extends: ours\n":                     "extends itself",
		"extends: films\nwithout: [cellar]\n": "films has no part cellar",
		"extends: films\nwithout: [server]\n": "parts is needed",
		"without: [server]\n":                 "extends none",
	} {
		if all, problems := own(content); len(all) != 1 || !strings.Contains(problems, want) {
			t.Errorf("%q: %d, %s", content, len(all), problems)
		}
	}
}

func TestCheckFile(t *testing.T) {
	for p, c := range map[string]struct {
		data string
		ok   bool
	}{
		AreasFile:                    {"media: films\n", true},
		Dir + "/films/" + File:       {good, true},
		Dir + "/Films/" + File:       {good, false},
		Dir + "/films/stacks/a.yaml": {player, true},
		Dir + "/films/stacks/b.yaml": {"services: {}\n", false},
		Dir + "/films/example.yaml":  {"anything: goes\n", true},
		"chains/films/" + File:       {"x: y\n", true},
		Dir + "/broken/" + File:      {"areas: [media]\n", false},
	} {
		if err := CheckFile(p, []byte(c.data)); (err == nil) != c.ok {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := CheckFile(AreasFile, []byte("{}\n")); err == nil {
		t.Error("no areas pass")
	}
}
