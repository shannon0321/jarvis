package assistantrt

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What a new main conversation is told: the last compaction's summary (Claude Code's or Codex's), and the messages
// after it, the newest kept.
func TestHandoffReadsTheLastSummaryAndWhatCameAfter(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"第一个问题"}}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"旧的摘要"}}`,
		`{"type":"system","subtype":"compact_boundary"}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":[{"type":"text","text":"示例摘要"}]}}`,
		`{"type":"user","message":{"role":"user","content":"之后的问题"}}`,
	}, "\n")
	summary, at := LastCompactSummary(strings.NewReader(jsonl))
	if summary != "示例摘要" || at != 4 {
		t.Fatalf("claude: %q at %d", summary, at)
	}
	if summary, at := LastCompactSummary(strings.NewReader(`{"type":"compacted","payload":{"message":"Codex 的摘要"}}`)); summary != "Codex 的摘要" || at != 1 {
		t.Fatalf("codex: %q at %d", summary, at)
	}
	if summary, at := LastCompactSummary(strings.NewReader(`{"type":"user","message":{"role":"user","content":"x"}}`)); summary != "" || at != 0 {
		t.Fatalf("never compacted: %q at %d", summary, at)
	}

	items := []proto.Item{
		{Seq: 1, Role: "user", Kind: proto.KindText, Text: "压缩前的问题"},
		{Seq: 5, Role: "user", Kind: proto.KindText, Text: "<persona-context kind=\"context\" title=\"接上旧主对话\" url=\"\">\n更早的\n</persona-context>\n<persona-context>\n快照\n</persona-context>\n之后的问题"},
		{Seq: 6, Role: "assistant", Kind: proto.KindToolUse, Text: "工具"},
		{Seq: 7, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("长", handoffTurnMax+50)},
		{Seq: 8, Role: "system", Kind: proto.KindNotice, Text: "提示"},
		{Seq: 9, Role: "user", Kind: proto.KindText, Text: "<persona-context kind=\"context\" title=\"接上旧主对话\" url=\"\">\n更早的\n</persona-context>\n<persona-context>\n快照\n</persona-context>\n"},
	}
	got := recentTurns(items, 4)
	if len(got) != 2 || got[0] != (HandoffTurn{Role: "user", Text: "之后的问题"}) || got[1].Role != "assistant" ||
		len([]rune(got[1].Text)) != handoffTurnMax+1 {
		t.Fatalf("recent: %+v", got)
	}
	var many []proto.Item
	for i := range 40 {
		many = append(many, proto.Item{Seq: i + 1, Role: "user", Kind: proto.KindText, Text: strings.Repeat("字", 700)})
	}
	got = recentTurns(many, 0)
	total := 0
	for _, t := range got {
		total += len([]rune(t.Text))
	}
	if len(got) == 0 || len(got) > handoffTurns || total > handoffRecentMax || got[len(got)-1].Text != many[39].Text {
		t.Fatalf("bounded, newest kept: %d messages, %d characters", len(got), total)
	}
}
