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
