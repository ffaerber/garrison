package textcut

import (
	"testing"
	"unicode/utf8"
)

func TestTo(t *testing.T) {
	s := "ab…cü"
	for n := -1; n <= len(s)+1; n++ {
		got := To(s, n)
		if !utf8.ValidString(got) || len(got) > max(n, 0) || s[:len(got)] != got {
			t.Errorf("To(%d) = %q", n, got)
		}
	}
	if To(s, 4) != "ab" || To(s, 5) != "ab…" || To(s, 100) != s {
		t.Errorf("%q %q", To(s, 4), To(s, 5))
	}
	if got := Clean("a\xe2\x80b\x00c…"); !utf8.ValidString(got) || got != "a�bc…" {
		t.Errorf("Clean = %q", got)
	}
}

func TestEnd(t *testing.T) {
	s := "one\ntwo\nthr…e"
	for n, want := range map[int]string{100: s, 11: "thr…e", 12: "two\nthr…e", 3: "e", 0: ""} {
		if got := End(s, n); got != want {
			t.Errorf("End(%d) = %q, want %q", n, got, want)
		}
	}
}
