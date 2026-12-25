package conversationlog

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBoundPreservesNormalizedContentAndBoundsAllFields(t *testing.T) {
	base := proto.Item{ID: "block-1", Seq: 3, Role: "assistant", Kind: proto.KindToolResult, Text: "result"}
	for _, tc := range []struct {
		name     string
		item     proto.Item
		complete bool
	}{
		{"full", base, true},
		{"truncated", func() proto.Item { it := base; it.FullSize = 90000; return it }(), false},
		{"lazy attachment", proto.Item{ID: "image-1", Seq: 4, Kind: proto.KindImage, Image: &proto.Image{Mime: "image/png", Lazy: true}}, false},
		{"large multibyte output", func() proto.Item { it := base; it.Text = strings.Repeat("界", MaxItemBytes); return it }(), false},
		{"large tool input", proto.Item{ID: "tool-1", Seq: 5, Kind: proto.KindToolUse, ToolInput: json.RawMessage(`{"value":"` + strings.Repeat("x", MaxItemBytes) + `"}`)}, false},
		{"large nested metadata", func() proto.Item {
			it := base
			it.Source = &proto.MessageSource{Kind: "conversation", Title: strings.Repeat("x", MaxItemBytes)}
			return it
		}(), false},
		{"escaped previews and metadata", func() proto.Item {
			it := base
			escaped := strings.Repeat("\x00", 512)
			it.Text = strings.Repeat("\x00", MaxItemBytes)
			it.ToolName = strings.Repeat("\x00", 256)
			it.ToolUseID, it.ClientMsgID, it.From = escaped, escaped, escaped
			it.Source = &proto.MessageSource{Kind: "conversation", ConversationID: escaped, Title: escaped}
			it.Injected = &proto.Injected{Kind: "context", Title: escaped, Machine: escaped, TodoID: escaped, Line: it.Text}
			return it
		}(), false},
		{"inline attachment", proto.Item{ID: "image-2", Seq: 6, Kind: proto.KindImage, Image: &proto.Image{Mime: "image/png", Data: strings.Repeat("a", MaxItemBytes)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, _ := json.Marshal(tc.item)
			got, _, err := EncodeBound(tc.item)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(got.Item)
			if err != nil || len(raw) > MaxItemBytes || got.Complete != tc.complete || got.Item.ID != tc.item.ID || got.Item.Seq != tc.item.Seq || !utf8.ValidString(got.Item.Text) {
				t.Fatalf("bounded bytes=%d complete=%v reference=%s/%d err=%v", len(raw), got.Complete, got.Item.ID, got.Item.Seq, err)
			}
			after, _ := json.Marshal(tc.item)
			if string(before) != string(after) {
				t.Fatal("changed source item")
			}
			if got.Complete && string(raw) != string(before) {
				t.Fatal("changed a complete item")
			}
		})
	}
}

func TestCoverageDoesNotHideMissingRanges(t *testing.T) {
	ranges := MergeRanges(nil, Range{10, 20})
	ranges = MergeRanges(ranges, Range{0, 5})
	if Covers(ranges, 0, 20) {
		t.Fatal("gap is not covered")
	}
	ranges = MergeRanges(ranges, Range{5, 10})
	if len(ranges) != 1 || !Covers(ranges, 0, 20) {
		t.Fatalf("adjacent ranges: %+v", ranges)
	}
	ranges = MergeRanges(ranges, Range{3, 8})
	if len(ranges) != 1 || Covers(ranges, 0, 21) {
		t.Fatalf("overlap: %+v", ranges)
	}
	if !Covers(MergeRanges(nil, Range{0, 0}), 0, 0) {
		t.Fatal("successful empty history lost")
	}
}

func TestWorkReceiptSurvivesSegmentProjectionAndBoundedStorage(t *testing.T) {
	t.Parallel()
	receipt := proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "target-box", SessionID: "target-peer", InputID: "target-input", Delivery: "visible", TodoID: "target-todo"}
	result := proto.Item{ID: "native-result", Seq: 2, Role: "user", Kind: proto.KindToolResult,
		ToolUseID: "native-call", Text: strings.Repeat("x", MaxItemBytes), WorkReceipt: &receipt}
	call := proto.Item{ID: "native-call", Seq: 1, Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "native-call"}
	first := Segment{ID: "old", Ordinal: 1}
	second := Segment{ID: "new", Ordinal: 2, Offset: 2}
	var callIDs []string
	for _, segment := range []Segment{second, first} {
		// Replay can observe a result before the call and can use the same
		// native IDs in two different physical histories.
		projected, ok, err := segment.Project(result, "source-box", "native-session", "history")
		if err != nil || !ok {
			t.Fatalf("project result: visible=%t, error=%v", ok, err)
		}
		row, raw, err := EncodeBound(projected)
		if err != nil || row.Complete || len(raw) > MaxItemBytes {
			t.Fatalf("bounded receipt result: %d bytes, complete=%t, error=%v", len(raw), row.Complete, err)
		}
		var stored proto.Item
		if err := json.Unmarshal(raw, &stored); err != nil {
			t.Fatal(err)
		}
		use, ok, err := segment.Project(call, "source-box", "native-session", "history")
		if err != nil || !ok || use.ToolUseID != stored.ToolUseID || use.Seq+1 != stored.Seq || stored.WorkReceipt == nil ||
			stored.WorkReceipt.InputID != receipt.InputID || stored.WorkReceipt.SessionID != receipt.SessionID || stored.WorkReceipt.TodoID != receipt.TodoID {
			t.Fatalf("replayed use=%+v receipt=%+v, visible=%t, error=%v", use, stored.WorkReceipt, ok, err)
		}
		callIDs = append(callIDs, use.ToolUseID)
	}
	if callIDs[0] == callIDs[1] || result.ToolUseID != "native-call" {
		t.Fatalf("segment call IDs = %v, native call = %s", callIDs, result.ToolUseID)
	}
	var v1 proto.Item
	if err := json.Unmarshal([]byte(`{"id":"v1-result","seq":2,"role":"user","kind":"tool_result","tool_use_id":"v1-call","text":"Legacy result"}`), &v1); err != nil || v1.WorkReceipt != nil || v1.ToolUseID != "v1-call" {
		t.Fatalf("legacy row = %+v, error=%v", v1, err)
	}
}
