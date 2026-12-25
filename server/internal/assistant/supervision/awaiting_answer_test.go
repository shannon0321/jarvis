package supervision

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAwaitingAnswerAndTurnErrorNotice(t *testing.T) {
	t.Parallel()
	toolTrail := []proto.Item{
		{Kind: proto.KindText, Role: "assistant", Text: "Checking files"},
		{Kind: proto.KindToolUse, Role: "assistant", ToolName: "read_file"},
		{Kind: proto.KindToolResult, Role: "user", Text: "ok"},
	}
	if !AwaitingAnswer(toolTrail) {
		t.Fatal("trailing tool result should await answer")
	}
	if got := TurnErrorNotice(toolTrail); got != "" {
		t.Fatalf("unexpected error notice: %q", got)
	}

	withErrorNotice := append(append([]proto.Item(nil), toolTrail...), proto.Item{
		Kind: proto.KindNotice, Role: "system", Text: "upstream stream reset",
		Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeAPIError}},
	})
	if AwaitingAnswer(withErrorNotice) {
		t.Fatal("terminal error notice after tool result must not keep awaiting answer")
	}
	if got := TurnErrorNotice(withErrorNotice); got != "upstream stream reset" {
		t.Fatalf("TurnErrorNotice = %q, want upstream stream reset", got)
	}

	withFinalReply := append(append([]proto.Item(nil), toolTrail...), proto.Item{
		Kind: proto.KindText, Role: "assistant", Text: "All checks passed.",
	})
	if AwaitingAnswer(withFinalReply) {
		t.Fatal("final assistant reply must not await answer")
	}
	if got := TurnErrorNotice(withFinalReply); got != "" {
		t.Fatalf("unexpected error notice after reply: %q", got)
	}
}

func TestAwaitingBookBoundsHoldAndResetsOnNewStretchOrClear(t *testing.T) {
	t.Parallel()
	var book AwaitingBook
	key := AwaitingKey{MachineID: "box", SessionID: "agy-1"}
	stretch1 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	t0 := stretch1.Add(time.Second)
	grace := 15 * time.Second

	if book.Hold(key, stretch1, t0, grace, nil) {
		t.Fatal("first hold must wait")
	}
	if book.Hold(key, stretch1, t0.Add(14*time.Second), grace, nil) {
		t.Fatal("hold before grace must still wait")
	}
	if !book.Hold(key, stretch1, t0.Add(grace), grace, nil) {
		t.Fatal("hold at grace deadline must expire")
	}

	// Clearing resets the timer; a new stretch starts a fresh grace window.
	stretch2 := stretch1.Add(time.Minute)
	if book.Hold(key, stretch2, stretch2, grace, nil) {
		t.Fatal("new stretch must start a fresh grace window")
	}
	book.Clear(key)
	if book.Hold(key, stretch2, stretch2.Add(2*grace), grace, nil) {
		t.Fatal("cleared hold must start fresh rather than expiring immediately")
	}
	book.Clear(key)
}
