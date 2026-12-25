package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A page opened or reconnected during a turn is sent the session's live text. Once a runtime retires the words it
// wrote before a tool call, which its transcript now holds, a new subscriber must not get them as a reply still being
// written: the page would show them under the tool call a second time.
func TestARetiredSegmentIsNotReplayedToAPageThatSubscribesMidTurn(t *testing.T) {
	const machine, session = "fixture-device", "fixture-session"
	key := [2]string{machine, session}
	before := "## Results\n\n- Read [note.txt](file:///tmp/work/note.txt).\n\nPlease decide the two items below:"
	anchor := func(rev uint32) proto.LiveAnchor { return proto.LiveAnchor{Turn: 1, InputSeq: 1, Rev: rev} }
	h := &Hub{}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: before, LiveAnchor: anchor(1)})
	h.itemsToSubscribers(machine, session, []proto.Item{
		{ID: "0#0", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Report the results"},
		{ID: "1#text", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "## Results\n\n- Read note.txt (/tmp/work/note.txt).\n\nPlease decide the two items below:"},
		{ID: "1#tool0", Seq: 2, Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "call_ask", ToolName: "ask_question"},
	}, itemSpan{}, false)

	// The segment ended with its model step: the runtime retires it.
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, LiveAnchor: anchor(2)})
	h.itemsToSubscribers(machine, session, []proto.Item{
		{ID: "2#0", Seq: 3, Role: "user", Kind: proto.KindToolResult, ToolUseID: "call_ask", Text: "confirmed"},
	}, itemSpan{}, false)
	for _, features := range []map[string]bool{nil, {proto.FeatureSessionStream: true}} {
		refreshed := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{key: true}, urlFeatures: features}
		h.sendLiveText(refreshed, machine, session)
		if len(refreshed.out) != 0 {
			t.Fatalf("retired words replayed to a new subscriber: %s", <-refreshed.out)
		}
	}

	// The reply goes on after the answer: a new subscriber gets only the new words, from their start.
	after := "Both items are confirmed."
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: after, LiveAnchor: anchor(3)})
	refreshed := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{key: true}, urlFeatures: map[string]bool{proto.FeatureSessionStream: true}}
	h.sendLiveText(refreshed, machine, session)
	if len(refreshed.out) != 1 {
		t.Fatalf("replayed %d frames, want the new words once", len(refreshed.out))
	}
	frame := <-refreshed.out
	var patch proto.SessionTextPatch
	if err := json.Unmarshal(frame, &patch); err != nil || patch.Offset != 0 || patch.Text != after || patch.Turn != 1 || patch.Rev != 3 {
		t.Fatalf("replayed %s", frame)
	}
	if strings.Contains(string(frame), "Please decide") {
		t.Fatalf("the words before the tool call came back with the new ones: %s", frame)
	}
}
