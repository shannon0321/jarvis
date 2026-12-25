package conversationlog

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCompletedTurnTelemetryUsesCanonicalEvidence(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	item := func(id string, seq int, role, kind string) proto.Item {
		return proto.Item{ID: id, Seq: seq, Role: role, Kind: kind, TS: at.Add(time.Duration(seq-1) * time.Second)}
	}
	input := item("input", 1, "user", proto.KindText)
	thinking := item("thinking", 2, "assistant", proto.KindThinking)
	thinking.Usage = []proto.TokenUsage{{ID: "request", Input: 20, CacheWrite: 2, CacheRead: 5}}
	queued := item("queued", 3, "user", proto.KindText)
	queued.Queued = true
	call := item("call", 4, "assistant", proto.KindToolUse)
	call.ToolUseID = "call-id"
	fold := item("fold", 5, "assistant", proto.KindFold)
	fold.Fold = &proto.Fold{Tools: 2, ThroughSeq: 6}
	answer := item("answer", 7, "assistant", proto.KindText)
	answer.Text, answer.FullSize = "你好", 24
	answer.Usage = []proto.TokenUsage{{ID: "request", Input: 20, CacheWrite: 2, CacheRead: 5, Output: 7},
		{ID: "agent:child", Input: 200, Output: 140}}
	end := item("end", 8, "system", proto.KindTurnDuration)
	end.TurnDuration = &proto.TurnDuration{DurationMS: 7100}
	next := item("next", 9, "user", proto.KindText)
	nextAnswer := item("next-answer", 10, "assistant", proto.KindText)
	nextAnswer.Text = "你好"
	items := []proto.Item{input, thinking, queued, call, call, fold, answer, end, next, nextAnswer}

	records := ProjectTurnTelemetry(items, false)
	if len(records) != 1 || records[0].InputID != input.ID || records[0].ThroughSeq != end.Seq {
		t.Fatalf("unexpected completed spans: %+v", records)
	}
	m := records[0].Telemetry
	if m.Turns != 1 || m.ToolCalls != 3 || m.OutputBytes != 24 || m.WallSource != "native" ||
		m.WallMS == nil || *m.WallMS != 7100 || m.TokenUsage != "reported" ||
		m.InputTokens == nil || *m.InputTokens != 22 || m.CachedTokens == nil || *m.CachedTokens != 5 ||
		m.OutputTokens == nil || *m.OutputTokens != 7 {
		t.Fatalf("unexpected native telemetry: %+v", m)
	}
	records = ProjectTurnTelemetry(items[1:], true)
	if len(records) != 1 || records[0].InputID != next.ID {
		t.Fatalf("reported a span with no initiating input: %+v", records)
	}
	m = records[0].Telemetry
	if m.OutputBytes != 6 || m.WallSource != "transcript" || m.WallMS == nil || *m.WallMS != 1000 ||
		m.TokenUsage != "unavailable" || m.InputTokens != nil || m.CachedTokens != nil || m.OutputTokens != nil {
		t.Fatalf("unexpected fallback telemetry: %+v", m)
	}
}

func TestTurnTelemetryOnlySumsFieldsKnownAcrossReports(t *testing.T) {
	var m proto.TurnTelemetry
	countTokens(&m, []proto.TokenUsage{
		{Input: 30, CacheRead: 7, Output: 0},
		{Input: 20, ReportedFields: &proto.TokenUsageFields{Input: true, Output: true}},
	})
	if m.TokenUsage != "partial" || m.InputTokens == nil || *m.InputTokens != 50 ||
		m.OutputTokens == nil || *m.OutputTokens != 0 || m.CachedTokens != nil {
		t.Fatalf("observed zero or incomplete counters lost: %+v", m)
	}
}
