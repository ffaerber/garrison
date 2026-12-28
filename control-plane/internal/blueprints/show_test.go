package blueprints

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"garrison/templates"
)

// The plan names the parts and what is not possible; what is needed to
// build, the stacks and briefs, only who builds reads.
func TestShow(t *testing.T) {
	files := templates.Files(templates.Platform)
	plan, err := Show(files, "media", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Jellyfin", "or Plex, when", "Not possible yet:", "Instead:", "Done when:"} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan has no %q:\n%s", want, plan)
		}
	}
	if strings.Contains(plan, "```yaml") || strings.Contains(plan, "How:") {
		t.Errorf("the plan holds how to build it:\n%s", plan)
	}
	build, _ := Show(files, "media", true)
	if !strings.Contains(build, "stacks/jellyfin.yaml:") || !strings.Contains(build, "stacks/filebrowser.yaml:") || !strings.Contains(build, "image: jellyfin/jellyfin:") {
		t.Errorf("no stacks:\n%s", build)
	}
	if home, _ := Show(files, "homepage", true); !strings.Contains(home, "Brief: ") || !strings.Contains(home, "Template: web") {
		t.Errorf("no brief:\n%s", home)
	}
	if _, err := Show(files, "castle", false); err == nil || !strings.Contains(err.Error(), "homepage, media") {
		t.Errorf("%v", err)
	}
}

func TestFind(t *testing.T) {
	files := templates.Files(templates.Platform)
	if got, err := Find(files, "media"); err != nil || !strings.Contains(got, "- media: ") || strings.Contains(got, "- homepage: ") {
		t.Errorf("%q %v", got, err)
	}
	if got, err := Find(files, "health"); err != nil || !strings.Contains(got, "no ready plan for this yet") {
		t.Errorf("%q %v", got, err)
	}
	if _, err := Find(files, "gardens"); err == nil || !strings.Contains(err.Error(), "media") {
		t.Errorf("%v", err)
	}
}

// tree is a Source of files by their path.
type tree map[string]string

func (t tree) in(dir string, folders bool) []string {
	seen := map[string]bool{}
	for p := range t {
		if rest, ok := strings.CutPrefix(p, dir+"/"); ok {
			if first, _, deeper := strings.Cut(rest, "/"); deeper == folders {
				seen[first] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
func (t tree) Dirs(_ context.Context, dir string) ([]string, error)  { return t.in(dir, true), nil }
func (t tree) Names(_ context.Context, dir string) ([]string, error) { return t.in(dir, false), nil }
func (t tree) Read(_ context.Context, p string) (string, error)      { return t[p], nil }

// Collect finds all Load needs.
func TestCollect(t *testing.T) {
	files, err := Collect(context.Background(), tree(templates.Files(templates.Platform)))
	if err != nil {
		t.Fatal(err)
	}
	all, areas, problems := Load(files)
	if len(all) < 2 || len(areas) == 0 || len(problems) != 0 || len(files["agents/commander/prompt.md"]) != 0 {
		t.Errorf("%d blueprints, %d areas, %q", len(all), len(areas), problems)
	}
}
