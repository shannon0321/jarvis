package conversationlog

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type TurnTelemetryRecord struct {
	InputID    string
	InputSeq   int
	ThroughSeq int
	Telemetry  proto.TurnTelemetry
}

type turn struct {
	input   proto.Item
	key     string
	last    time.Time
	through int
	worked  bool
	closed  bool
	wall    *int64
	tools   int
	toolIDs map[string]bool
	output  int64
	usage   []proto.TokenUsage
}

// ProjectTurnTelemetry uses complete spans beginning at an observed input. An open tail is
// emitted only when the caller has independent foreground completion evidence.
func ProjectTurnTelemetry(items []proto.Item, tailClosed bool) []TurnTelemetryRecord {
	var out []TurnTelemetryRecord
	var active *turn
	finish := func(closed bool) {
		if active != nil && (active.closed || closed && active.worked) {
			out = append(out, active.record())
		}
	}
	for _, item := range items {
		if key, input := inputKey(item); input {
			if active == nil || active.key != key {
				finish(true)
				active = &turn{input: item, key: key, through: item.Seq, toolIDs: make(map[string]bool)}
			}
			if item.TurnEndedAt != nil {
				active.observe(item)
			}
			continue
		}
		if active != nil {
			active.observe(item)
		}
	}
	finish(tailClosed)
	return out
}

func inputKey(item proto.Item) (string, bool) {
	if item.Queued && !item.Wake || item.ToolUseID != "" {
		return "", false
	}
	if item.Facets != nil && item.Facets.Input != nil {
		if item.Facets.TurnID != "" {
			return item.Facets.TurnID, true
		}
	} else if item.Role != "user" || item.Kind != proto.KindText && item.Kind != proto.KindImage {
		return "", false
	}
	key, _, _ := strings.Cut(item.ID, "#")
	return key, key != ""
}

func (t *turn) observe(item proto.Item) {
	if item.Facets != nil && t.input.Facets != nil && item.Facets.TurnID != "" &&
		t.input.Facets.TurnID != "" && item.Facets.TurnID != t.input.Facets.TurnID {
		return
	}
	if item.TurnEndedAt != nil {
		defer func() {
			t.closed = true
			t.last = later(t.last, *item.TurnEndedAt)
			t.through = max(t.through, item.Seq)
		}()
	}
	if item.Kind == proto.KindTurnDuration {
		if d := item.TurnDuration; d != nil && d.DurationMS >= 0 {
			t.wall = proto.Int64(d.DurationMS)
		}
		t.close(item)
		return
	}
	if item.Facets != nil && item.Facets.Notice != nil && item.Facets.Notice.Code == proto.NoticeCodeInterrupted {
		t.close(item)
		return
	}
	if t.closed {
		return
	}
	if item.Fold != nil {
		t.tools += item.Fold.Tools
		t.last = later(t.last, item.Fold.Until)
		t.through = max(t.through, item.Fold.ThroughSeq)
		t.usage = append(t.usage, item.Fold.Usage...)
	}
	switch item.Kind {
	case proto.KindToolUse:
		id := item.ToolUseID
		if id == "" || !t.toolIDs[id] {
			t.tools++
			t.toolIDs[id] = true
		}
	case proto.KindText:
		if item.Role != "assistant" {
			return
		}
		bytes := len(item.Text)
		if item.FullSize > 0 {
			bytes = item.FullSize
		}
		t.output += int64(bytes)
	case proto.KindToolResult, proto.KindThinking, proto.KindFold:
	default:
		// A notice can carry real usage (for example, context compaction).
		t.usage = append(t.usage, item.Usage...)
		return
	}
	t.worked = true
	t.last = later(t.last, item.TS)
	t.through = max(t.through, item.Seq)
	t.usage = append(t.usage, item.Usage...)
}

func (t *turn) close(item proto.Item) {
	t.closed = true
	t.last = later(t.last, item.TS)
	t.through = max(t.through, item.Seq)
	t.usage = append(t.usage, item.Usage...)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (t *turn) record() TurnTelemetryRecord {
	m := proto.TurnTelemetry{Turns: 1, ToolCalls: t.tools, OutputBytes: t.output, TokenUsage: "unavailable"}
	if t.wall != nil {
		m.WallMS, m.WallSource = t.wall, "native"
	} else if !t.input.TS.IsZero() && !t.last.IsZero() && !t.last.Before(t.input.TS) {
		m.WallMS, m.WallSource = proto.Int64(t.last.Sub(t.input.TS).Milliseconds()), "transcript"
	}
	countTokens(&m, t.usage)
	return TurnTelemetryRecord{InputID: t.input.ID, InputSeq: t.input.Seq, ThroughSeq: t.through, Telemetry: m}
}
