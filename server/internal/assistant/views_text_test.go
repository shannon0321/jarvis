package assistant

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/mdtext"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCardFallbackPrecedesSummaryClipping(t *testing.T) {
	text := "Conclusion\n```persona-view\n{\"fallback\":\"Readable progress\",\"sections\":[]}\n```\n"
	if got := mdtext.Clip(text, 600); strings.Contains(got, "sections") || !strings.Contains(got, "Readable progress") {
		t.Fatalf("summary %q", got)
	}
	if got := transcriptText("Example", "", []proto.Item{{Role: "assistant", Kind: proto.KindText, Text: text}}); strings.Contains(got, "sections") || !strings.Contains(got, "Readable progress") {
		t.Fatalf("context %q", got)
	}
}
