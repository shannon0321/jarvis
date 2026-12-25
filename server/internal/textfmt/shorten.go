package textfmt

import (
	"strings"
)

// Shorten cuts s to at most n runes, with … when it cut.
func Shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ClipMiddle is s as one line (OneLine) of at most n runes: when it is longer, its start and its last quarter (where a
// result usually is) around "…".
func ClipMiddle(s string, n int) string {
	r := []rune(OneLine(s))
	if len(r) <= n {
		return string(r)
	}
	tail := n / 4
	return string(r[:max(n-tail-1, 0)]) + "…" + string(r[len(r)-tail:])
}
