package agy

import (
	"testing"
	"time"
)

func TestInputAnnotationsApplyAfterExportWithoutChangingHistory(t *testing.T) {
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	const at = "2026-01-01T00:00:10Z"
	agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", at, "First native input"))
	reader := New(Dependencies{Clock: testClock{}})
	first := readFixture(t, reader, ref)
	if err := ref.RecordClientInput(0, nativeTime(at).Add(100*time.Millisecond), "request-fixture"); err != nil {
		t.Fatal(err)
	}
	next := readFixture(t, reader, ref)
	if next.History() != first.History() || first.items[0].ClientMsgID != "" || next.items[0].ClientMsgID != "request-fixture" {
		t.Fatalf("annotation displaced history or failed: original=%q annotated=%q", first.items[0].ClientMsgID, next.items[0].ClientMsgID)
	}
	if changed := next.Updates(first, 1); len(changed) != 1 || changed[0].ClientMsgID != "request-fixture" {
		t.Fatalf("existing subscriber did not see the annotation: %+v", changed)
	}
}
