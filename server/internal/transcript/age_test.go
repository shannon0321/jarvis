package transcript

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestConsumedResultsPreserveOpenCallsEvidenceAndNativeBytes(t *testing.T) {
	t.Parallel()
	original := "summary\n" + strings.Repeat("line ", 1200)
	items := []proto.Item{
		{Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "a", ToolName: "read"},
		{ID: "result", Kind: proto.KindToolResult, ToolUseID: "a", Text: original, Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}},
		{Role: "assistant", Kind: proto.KindText, Text: "done"},
		{Role: "user", Kind: proto.KindText, Text: "next"},
	}
	got := AgeResults(items, "session", "generation")
	if len(got[1].Text) > 512 || got[0].ToolUseID != got[1].ToolUseID || got[1].FullSize != len(original) || items[1].Text != original {
		t.Fatal("broken projection")
	}
	refs := SummaryReferences(items, "session", "generation")
	var ref map[string]any
	if len(refs) != 1 || json.Unmarshal(refs[0], &ref) != nil || ref["item_id"] != "result" || ref["status"] != "ok" || ref["call_id"] != "a" || ref["history"] != "generation" {
		t.Fatal(ref)
	}
	keep := func(rows []proto.Item) {
		t.Helper()
		if len(ConsumedResults(rows, "session", "gen")) > 0 {
			t.Fatal("lost unresolved evidence")
		}
	}
	keep(items[:3])
	keep(items[1:])
	keep(append(items, items[1]))
	keep(append(items, proto.Item{Kind: proto.KindImage, ToolUseID: "a"}))
	items[1].IsError = true
	keep(items)
	items[1].IsError = false
	items[1].Stored = &proto.StoredItem{}
	keep(items)
	items[1].Stored = nil
	items[1].Outcome.ExitCode = new(1)
	keep(items)
}

func TestResultReferenceCutsLongUnbrokenUTF8AtRuneBoundary(t *testing.T) {
	t.Parallel()
	for _, text := range []string{strings.Repeat("\u754c", 4096), "a" + strings.Repeat("\U0001f680", 4096)} {
		it := proto.Item{ID: "result", Kind: proto.KindToolResult, Text: text, Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}}
		ref := resultReference("session", "history", "call", "read", it)
		var summary struct{ Summary string }
		if err := json.Unmarshal([]byte(ref), &summary); err != nil || !strings.HasPrefix(text, strings.TrimSuffix(summary.Summary, "…")) || utf8.RuneCountInString(summary.Summary) != 97 {
			t.Fatalf("invalid result summary: %v", err)
		}
		for _, limit := range []int{-1, 0, 1, 511, 512, len(text), len(text) + 1} {
			end := pageCut(text, limit)
			if end < 0 || end > min(len(text), max(0, limit)) || !utf8.ValidString(text[:end]) || limit == 512 && end < 509 {
				t.Fatalf("limit=%d cut=%d", limit, end)
			}
		}
	}
}
