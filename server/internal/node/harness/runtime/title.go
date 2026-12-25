package runtime

import (
	"strings"
	"unicode"
	"unicode/utf16"
)

// paseoTitleMax is the most UTF-16 code units of a title Paseo derives from a prompt (MAX_INITIAL_AGENT_TITLE_CHARS).
const paseoTitleMax = 60

// PaseoPromptTitle is the title Paseo gives an agent from its first prompt when nobody named it (deriveInitialAgentTitle):
// the first line with anything but white space on it, its white space runs one space each, at most paseoTitleMax
// UTF-16 code units, trimmed. White space is JavaScript's. A cut inside a character outside the BMP keeps the first
// half of its surrogate pair, which reaches Go as U+FFFD. "" for a prompt without such a line.
func PaseoPromptTitle(prompt string) string {
	var line string
	for l := range strings.SplitSeq(prompt, "\n") {
		if l = strings.TrimFunc(l, jsSpace); l != "" {
			line = l
			break
		}
	}
	var b strings.Builder
	units, space := 0, false
	for _, r := range line {
		if jsSpace(r) {
			space = true
			continue
		}
		if space {
			if units == paseoTitleMax {
				break
			}
			b.WriteByte(' ')
			units++
			space = false
		}
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if units+n > paseoTitleMax {
			if units < paseoTitleMax {
				b.WriteRune(unicode.ReplacementChar)
			}
			break
		}
		b.WriteRune(r)
		units += n
	}
	return strings.TrimRightFunc(b.String(), jsSpace)
}

// jsSpace is JavaScript's white space (\s, String.prototype.trim): Go's, without U+0085 and with U+FEFF.
func jsSpace(r rune) bool {
	return r == '\uFEFF' || r != '\u0085' && unicode.IsSpace(r)
}
