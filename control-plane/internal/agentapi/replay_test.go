package agentapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"garrison/control-plane/internal/sandbox"
)

// TestReplay feeds recorded turns (testdata/replay: Pi's events, as a trace
// keeps them, and what the person must read) through the harness again,
// with no sandbox and no LLM: a harness bug found on a real turn adds its
// turn here, and stays fixed (docs/ideas.md, "Evals", replay).
func TestReplay(t *testing.T) {
	files, _ := filepath.Glob("testdata/replay/*.json")
	if len(files) == 0 {
		t.Fatal("no recorded turns")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var c struct {
				Events []sandbox.Event
				Expect struct {
					Answer, Question, Err string
					Next                  []string
				}
			}
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Fatal(err)
			}
			got := Replay(c.Events)
			for _, m := range []struct{ name, re, s string }{
				{"answer", c.Expect.Answer, got.Answer}, {"question", c.Expect.Question, got.Question}, {"error", c.Expect.Err, got.Err},
			} {
				if m.re == "" && m.s != "" && m.name != "answer" {
					t.Errorf("%s %q, want none", m.name, m.s)
				} else if m.re != "" && !regexp.MustCompile("(?s)"+m.re).MatchString(m.s) {
					t.Errorf("%s %q does not match %q", m.name, m.s, m.re)
				}
			}
			if c.Expect.Next != nil && !slices.Equal(got.Next, c.Expect.Next) {
				t.Errorf("next %q, want %q", got.Next, c.Expect.Next)
			}
		})
	}
}
