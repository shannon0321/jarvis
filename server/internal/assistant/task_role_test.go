package assistant

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestWorkerRoleIsHiddenInTheFirstPrompt(t *testing.T) {
	s, f, _ := taskHandoffTestFixture(t, "claude")
	prompt := taskHandoffTestStart(t, s, f)
	const header = "<persona-context kind=\"conversation-role\">\n"
	if !strings.HasPrefix(prompt, header) || strings.Count(prompt, header) != 1 || !strings.Contains(prompt, "report_to_supervisor") {
		t.Fatalf("worker role missing from the first prompt: %q", prompt)
	}
	if visible := strings.TrimSpace(transcript.StripHiddenContext(prompt)); !strings.HasPrefix(visible, "Inspect the regression") || strings.Contains(visible, "report_to_supervisor") {
		t.Fatalf("visible assignment: %q", visible)
	}
}
