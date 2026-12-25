package itemframes

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestEncodedRowsPreserveTheJournalAndEventJSON(t *testing.T) {
	for _, items := range [][]proto.Item{
		nil,
		{},
		{{ID: "o0", Seq: 4, Kind: proto.KindText, Role: "assistant", Text: "<>& 前 😀 \u2028\n"},
			{ID: "o1", Seq: 1, Kind: proto.KindToolUse, ToolInput: json.RawMessage(`{ "text" : "hello" }`)}},
	} {
		page := Page{Items: items, MoreAfter: true, Span: Span{History: "example"}}
		encoded, err := EncodeItems(items)
		if err != nil {
			t.Fatal(err)
		}
		got, err := encoded.Page(page)
		want, marshalErr := Marshal(page)
		if err != nil || marshalErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("journal JSON = %s, %v; want %s, %v", got, err, want, marshalErr)
		}

		address := [2]string{"fixture-machine", "session"}
		event := UpdateEvent(address, page, "fixture:5")
		event["details"] = map[string]any{"items": []proto.Item{}}
		batch := encoded.Frames(address[0], address[1], event)
		want, err = Marshal(event)
		if err != nil || len(batch) != 1 || !bytes.Equal(batch[0], want) {
			t.Fatalf("event JSON = %q; want %s, %v", batch, want, err)
		}
	}
}

func TestSplitFramesKeepNonAdjacentSameSequenceRowsAtomic(t *testing.T) {
	items := []proto.Item{
		{ID: "old#0", Seq: 3, Text: strings.Repeat("前😀", 6000)},
		{ID: "later#0", Seq: 7, Text: "Later line"},
		{ID: "old#1", Seq: 3, Text: strings.Repeat("继续", 6000)},
	}
	from, to := 5, 9
	page := Page{Items: items, MoreAfter: true, Span: Span{History: "history", FromSeq: &from, ToSeq: &to}}
	address := [2]string{"fixture-machine", "session"}
	event := UpdateEvent(address, page, "fixture:10")
	frames := Frames(address[0], address[1], event)
	if len(frames) < 3 {
		t.Fatalf("only %d frames for a fragmented group plus a complete frame", len(frames))
	}
	var earlier bytes.Buffer
	for i, frame := range frames[:len(frames)-1] {
		var part FragmentFrame
		if err := json.Unmarshal(frame, &part); err != nil || len(frame) > FrameLimit ||
			part.Type != "item_fragment" || part.Part.Index != i || part.Part.Total != len(frames)-1 {
			t.Fatalf("fragment %d: %d bytes, index=%d total=%d, %v", i, len(frame), part.Part.Index, part.Part.Total, err)
		}
		earlier.Write(part.Part.Data)
	}
	decode := func(raw []byte) (Page, string) {
		t.Helper()
		var event struct {
			Page
			Cursor string `json:"item_cursor"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		return event.Page, event.Cursor
	}
	group, cursor := decode(earlier.Bytes())
	if !reflect.DeepEqual(group.Items, []proto.Item{items[0], items[2]}) ||
		*group.FromSeq != from || *group.ToSeq != from || group.MoreAfter || cursor != "" {
		t.Fatalf("the first group changed coverage, cursor, or its rows: %d items, cursor %q", len(group.Items), cursor)
	}
	last, cursor := decode(frames[len(frames)-1])
	if !reflect.DeepEqual(last.Items, []proto.Item{items[1]}) ||
		*last.FromSeq != from || *last.ToSeq != to || !last.MoreAfter || cursor != "fixture:10" {
		t.Fatalf("the last group did not settle coverage and cursor: %d items, cursor %q", len(last.Items), cursor)
	}
}

func TestNewestBacklogFragmentsCommitOneCoverageSpan(t *testing.T) {
	t.Parallel()
	rows := []proto.Item{{ID: "start", Seq: 101, Text: strings.Repeat("a", FrameLimit/2)}, {ID: "end", Seq: 102, Text: strings.Repeat("b", FrameLimit/2)}}
	event := map[string]any{"items": rows, "has_more": true, "from_seq": 100, "to_seq": 102, "backlog": true, "history": "generation"}
	frames := Frames("machine", "session", event)
	var body bytes.Buffer
	for i, raw := range frames {
		var frame FragmentFrame
		if json.Unmarshal(raw, &frame) != nil || frame.Type != "item_fragment" || frame.Part.Index != i || frame.Part.Total != len(frames) {
			t.Fatalf("part %d exposed a partial snapshot", i)
		}
		body.Write(frame.Part.Data)
	}
	var page Page
	if len(frames) < 2 || json.Unmarshal(body.Bytes(), &page) != nil || !page.HasMore || *page.FromSeq != 100 || *page.ToSeq != 102 || !reflect.DeepEqual(page.Items, rows) {
		t.Fatal("incomplete backlog")
	}
}
