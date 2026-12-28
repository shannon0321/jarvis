package codex

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCompanionAcknowledgesCanonicalSourceRows(t *testing.T) {
	t.Parallel()
	r := &Runtime{}
	session := &companionSession{history: "thread:1", items: []proto.Item{
		{ID: "call", Seq: 1},
		{ID: "result", Seq: 2},
	}}
	read, err := r.read(session, "session.items", runtimeParams{StrictRead: true, SourceRows: true, Before: 3, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	page, ok := read.(map[string]any)
	if !ok || page["strict_read"] != true || page["from_seq"] != 1 || page["to_seq"] != 2 {
		t.Fatalf("unproven companion coverage: %+v", read)
	}
}
