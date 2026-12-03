package stack

import (
	"strings"
	"testing"
)

func TestParseTransfer(t *testing.T) {
	tr, err := ParseTransfer([]byte("repo: freezedryer\nstack: freezedryer\nto: freezedryer\nroutines: [fd-news]\nsecrets: [fd-token]\n"), "research")
	if err != nil || tr.What() != "the repo freezedryer, the stack freezedryer, 1 routine and 1 secret" {
		t.Errorf("%v: %+v %q", err, tr, tr.What())
	}
	for in, want := range map[string]string{
		"to: lab\n":                        "repo or stack must name what goes",
		"repo: x\nto: research\n":          "to is research itself",
		"repo: x\nto: garrison\n":          "garrison holds the platform",
		"repo: config\nto: lab\n":          "the config repo stays",
		"repo: x\nto: lab\nsecrets: [A]\n": "not a secret's name",
		"repo: x\nto: lab\nwhat: y\n":      "field what not found",
	} {
		if _, err := ParseTransfer([]byte(in), "research"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

// Routines are split and joined entry by entry, as they were written.
func TestRoutinesMove(t *testing.T) {
	data := "# the unit's routines\n- name: daily\n  agent: sentry\n  every: 24h\n- name: fd-news # freeze dryers\n  chain: news-page\n  every: 24h\n"
	taken, kept, ok := SplitRoutines([]byte(data), []string{"fd-news"})
	if !ok || !strings.Contains(taken, "name: fd-news # freeze dryers") || strings.Contains(taken, "daily") || !strings.Contains(kept, "name: daily") || strings.Contains(kept, "fd-news") {
		t.Errorf("taken:\n%s\nkept:\n%s", taken, kept)
	}
	joined, ok := AppendRoutines([]byte("- name: weekly\n  agent: coder\n  every: 168h\n"), taken)
	if !ok || RoutineNamesString(joined) != "weekly fd-news" {
		t.Errorf("joined:\n%s", joined)
	}
	if joined, ok := AppendRoutines(nil, taken); !ok || RoutineNamesString(joined) != "fd-news" {
		t.Errorf("into none:\n%s", joined)
	}
	if _, kept, _ := SplitRoutines([]byte("- name: fd-news\n"), []string{"fd-news"}); kept != "" {
		t.Errorf("all taken, kept %q", kept)
	}
}

func RoutineNamesString(s string) string { return strings.Join(RoutineNames([]byte(s)), " ") }
