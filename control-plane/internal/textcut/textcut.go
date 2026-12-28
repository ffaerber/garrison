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

// End is the last whole lines of s, at most n bytes; of a line longer than
// that, its end.
func End(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - max(n, 0)
	if j := strings.IndexByte(s[i:], '\n'); j >= 0 && i+j+1 < len(s) {
		return s[i+j+1:]
	}
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// Clean is s as a database takes it: without bytes that are no character,
// nor NUL, which Postgres has no text for.
func Clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}
