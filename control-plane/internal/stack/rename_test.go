package stack

import (
	"strings"
	"testing"
)

func TestParseRename(t *testing.T) {
	r, err := ParseRename([]byte("from: garrison-k3s\nto: pluto\n"))
	if err != nil || r.From != "garrison-k3s" || r.To != "pluto" {
		t.Fatalf("%+v %v", r, err)
	}
	for in, want := range map[string]string{
		"from: a\nto: Pluto\n":        "not a machine's name",
		"from: a\nto: 9lives\n":       "not a machine's name",
		"from: a\nto: a\n":            "the same name",
		"to: pluto\n":                 "from must name a machine",
		"from: a\nto: b\nwhen: now\n": "not a rename",
	} {
		if _, err := ParseRename([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}
