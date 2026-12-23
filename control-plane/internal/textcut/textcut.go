// Package textcut cuts text between characters, never inside one. A cut
// through the bytes of a "…" or an "ü" is no text any more: Postgres
// refused the steps of a turn for it, and the agent's answer with them.
package textcut

import (
	"strings"
	"unicode/utf8"
)

// To is s cut to at most n bytes, at a character's end.
func To(s string, n int) string {
	if n < 0 {
		n = 0
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Clean is s as a database takes it: without bytes that are no character,
// nor NUL, which Postgres has no text for.
func Clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}
