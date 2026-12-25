package node

import (
	"slices"
	"strings"
	"testing"
)

// Claude Code's question after a turn stopped on a usage limit is answered with its first choice only when that
// choice is the selected one; other screens get nothing (#6237).
func TestLimitQuestionKeys(t *testing.T) {
	q := screenFixture(t, "claude-limit-question.txt")
	if got := limitQuestionKeys(q); !slices.Equal(got, []string{"enter"}) {
		t.Fatalf("on the question: %q", got)
	}
	moved := strings.Replace(strings.Replace(q, "❯ 1.", "  1.", 1), "  2. Wait here", "❯ 2. Wait here", 1)
	if got := limitQuestionKeys(moved); got != nil {
		t.Errorf("with another choice selected: %q", got)
	}
	if got := limitQuestionKeys(screenFixture(t, "claude-2.1.312-empty-162.txt")); got != nil {
		t.Errorf("on an empty input box: %q", got)
	}
}
