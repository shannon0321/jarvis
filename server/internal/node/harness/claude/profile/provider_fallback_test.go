package profile

import (
	"slices"
	"strings"
	"testing"
)

// The models Claude Code 2.1.322 was seen falling back to: a version that moves elsewhere changes refusalFallbackModels
// and this list together.
func TestRefusalFallbackModelsAsObserved(t *testing.T) {
	want := []string{"claude-opus-4-8", "claude-opus-5", "claude-sonnet-5"}
	if got := strings.Fields(refusalFallbackModels); !slices.Equal(got, want) {
		t.Fatalf("refusalFallbackModels = %q, want %q", got, want)
	}
}
