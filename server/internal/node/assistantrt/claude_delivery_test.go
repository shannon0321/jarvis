package assistantrt

import (
	"strings"
	"testing"
)

// The note asks for one sentence in the user's language before the next tool call: what it is doing, how long or what
// it waits for; it says the work went to the background only when it did.
func TestInterjectNote(t *testing.T) {
	for _, background := range []bool{false, true} {
		text := ClaudeInput("", "go on", nil, nil, true, background).Content[0]["text"].(string)
		for _, want := range []string{`title="Interjection"`, "Before calling the next tool", "in the user's language", "what you are doing and how long it will take or what you are waiting for"} {
			if !strings.Contains(text, want) {
				t.Errorf("background %v: no %q in\n%s", background, want, text)
			}
		}
		if got := strings.Contains(text, "has moved to the background"); got != background {
			t.Errorf("background %v: says it went to the background: %v\n%s", background, got, text)
		}
	}
}
