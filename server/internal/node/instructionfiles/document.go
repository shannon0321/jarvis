package instructionfiles

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	startMarker = "<!-- persona:user-notes:start -->"
	endMarker   = "<!-- persona:user-notes:end -->"
)

func document(system, heading, notes string) (string, string) {
	prefix := strings.TrimRight(system, "\n") + "\n\n" + heading + "\n\n" + startMarker + "\n"
	return prefix + escapeNotes(assistantwire.NormalizeNotes(notes), true) + "\n" + endMarker + "\n", prefix
}

// splitNotes validates the framing and folds an append after the closing marker
// into the same notes. The caller has already checked the exact system prefix.
func splitNotes(tail string) (string, bool) {
	tail = strings.ReplaceAll(tail, "\r\n", "\n")
	if tail == endMarker || strings.HasPrefix(tail, endMarker+"\n") {
		return assistantwire.NormalizeNotes(strings.TrimPrefix(tail, endMarker)), true
	}
	before, after, ok := strings.Cut("\n"+tail+"\n", "\n"+endMarker+"\n")
	if !ok {
		return "", false
	}
	inline := assistantwire.NormalizeNotes(escapeNotes(before, false))
	appended := assistantwire.NormalizeNotes(after)
	if inline == "" || appended == "" {
		return inline + appended, true
	}
	return inline + "\n\n" + appended, true
}

// A note can discuss the markers themselves. Escape only delimiter-shaped lines
// so a trip through disk preserves the original Markdown and its framing.
func escapeNotes(text string, encode bool) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		switch strings.TrimLeft(line, "\\") {
		case startMarker, endMarker:
			if encode {
				lines[i] = "\\" + line
			} else {
				lines[i] = strings.TrimPrefix(line, "\\")
			}
		}
	}
	return strings.Join(lines, "\n")
}
