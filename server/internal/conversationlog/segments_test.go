package conversationlog

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSegmentProjectionKeepsLegacyIdentityAndPhysicalLineOffsets(t *testing.T) {
	end := 100 // Only two normalized items, but one hundred physical lines.
	first := Segment{ID: "one", Ordinal: 1, FrozenEnd: &end}
	second := Segment{ID: "two", Ordinal: 2, Offset: end}
	physical := proto.Item{ID: "line1#0", Seq: 1, Role: "user", Kind: proto.KindText, Text: "same words", SourceFingerprint: "record"}
	legacy, ok, err := first.Project(physical, "root", "chat", "h1")
	if err != nil || !ok || legacy.ID != physical.ID || legacy.Seq != 1 || legacy.SourceFingerprint != "record" {
		t.Fatalf("changed the first segment: %+v %v", legacy, err)
	}
	next, ok, err := second.Project(physical, "root", "chat", "h1")
	if err != nil || !ok || next.ID == legacy.ID || next.Seq != 101 || !proto.PositionalItemID(next.ID) {
		t.Fatalf("overlapping segment identity: %+v %v", next, err)
	}
	segment, source, ok := proto.ParseSegmentItemID(next.ID)
	if !ok || segment != "two" || source != physical.ID {
		t.Fatalf("source reference %q %q", segment, source)
	}
	// Filling a missing earlier physical line changes no later cursor.
	physical.Seq = 50
	if _, ok, err := first.Project(physical, "root", "chat", "h1"); err != nil || !ok {
		t.Fatal(err)
	}
	if next, _, _ := second.Project(proto.Item{ID: "later", Seq: 1}, "root", "chat", "h1"); next.Seq != 101 {
		t.Fatal(next.Seq)
	}
	for _, kind := range []string{"title", "wake", "queued"} {
		if _, ok, err := first.Project(proto.Item{ID: kind, Seq: 101, Wake: kind == "wake", Queued: kind == "queued"}, "root", "chat", "h1"); err != nil || ok {
			t.Fatalf("retired tail projected: %s %v", kind, err)
		}
	}
	from, through, err := second.Span(0, 0)
	if err != nil || from != 100 || through != 100 {
		t.Fatalf("missing empty boundary bridge: %d %d %v", from, through, err)
	}
}

func TestSegmentProjectionRewritesReferencesWithoutMutatingSource(t *testing.T) {
	s := Segment{ID: "second", Ordinal: 2, Offset: 100}
	it := proto.Item{ID: "tool", Seq: 2, Stored: &proto.StoredItem{MachineID: "physical", SessionID: "private", History: "source", ItemID: "tool"},
		Fold: &proto.Fold{ThroughSeq: 5, ThroughID: "last", LatestThinking: &proto.Item{ID: "thought", Seq: 3}}}
	before, _ := json.Marshal(it)
	got, ok, err := s.Project(it, "logical-machine", "logical-chat", "logical-history")
	if err != nil || !ok {
		t.Fatal(err)
	}
	if got.Stored.MachineID != "logical-machine" || got.Stored.SessionID != "logical-chat" || got.Stored.History != "logical-history" || got.Stored.ItemID != got.ID {
		t.Fatalf("physical reference escaped %+v", got.Stored)
	}
	if got.Fold.ThroughSeq != 105 || got.Fold.ThroughID != s.ItemID("last") || got.Fold.LatestThinking.Seq != 103 {
		t.Fatalf("fold is not projected %+v", got.Fold)
	}
	after, _ := json.Marshal(it)
	if string(before) != string(after) {
		t.Fatal("mutated runtime-owned pointers")
	}
}

func TestSegmentProjectionRejectsInt32Overflow(t *testing.T) {
	s := Segment{ID: "boundary", Ordinal: 2, Offset: MaxLogicalSeq - 1}
	if seq, err := s.Seq(1); err != nil || seq != MaxLogicalSeq {
		t.Fatalf("last safe cursor %d %v", seq, err)
	}
	if _, err := s.Seq(2); !errors.Is(err, ErrSequenceOverflow) {
		t.Fatalf("overflow accepted: %v", err)
	}
	if _, err := s.Seq(-1); err == nil {
		t.Fatal("negative cursor accepted")
	}
}

func TestSegmentProjectionNamesTheRowsCallsAsItsItems(t *testing.T) {
	row := func() proto.Session {
		return proto.Session{
			Subagents: []proto.Subagent{{ID: "a", ToolUseID: "call-a"}, {ID: "nested"}},
			Workflows: []proto.Workflow{{TaskID: "w", ToolUseID: "call-w"}},
		}
	}
	for _, s := range []Segment{{ID: "one", Ordinal: 1}, {ID: "two", Ordinal: 2, Offset: 100}} {
		call := func(id string) string {
			it, _, err := s.Project(proto.Item{ID: "line1#0", Seq: 1, Kind: proto.KindToolUse, ToolUseID: id}, "root", "chat", "h1")
			if err != nil {
				t.Fatal(err)
			}
			return it.ToolUseID
		}
		source := row()
		got := s.ProjectSession(source)
		if got.Subagents[0].ToolUseID != call("call-a") || got.Workflows[0].ToolUseID != call("call-w") {
			t.Errorf("segment %d: the row says %q and %q, the chat %q and %q", s.Ordinal,
				got.Subagents[0].ToolUseID, got.Workflows[0].ToolUseID, call("call-a"), call("call-w"))
		}
		if got.Subagents[1].ToolUseID != "" {
			t.Errorf("segment %d: a call was made up: %q", s.Ordinal, got.Subagents[1].ToolUseID)
		}
		if !reflect.DeepEqual(source, row()) {
			t.Errorf("segment %d: mutated the runtime's lists: %+v", s.Ordinal, source)
		}
	}
}
