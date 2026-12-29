package agy

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInputAnnotationsApplyAfterExportWithoutChangingHistory(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	const at = "2026-01-01T00:00:10Z"
	touch := fixtureRevisions(t)
	touch(agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", at, "First native input")))
	reader := New(Dependencies{Clock: testClock{}})
	defer reader.stopSweep()
	first := readFixture(t, reader, ref)
	if err := ref.RecordClientInput(0, ClientInput{At: nativeTime(at).Add(100 * time.Millisecond), ID: "request-fixture", Steer: true}); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Join(ref.Root, "brain", ref.Conversation, inputPath))
	next, cold := checkExactReaderProjection(t, reader, ref, first, first)
	if next.rev <= first.rev || cold.rev != next.rev {
		t.Fatalf("annotation revision: before=%d after=%d cold=%d", first.rev, next.rev, cold.rev)
	}
	if next.History() != first.History() || first.items[0].ClientMsgID != "" || next.items[0].ClientMsgID != "request-fixture" {
		t.Fatalf("annotation displaced history or failed: original=%q annotated=%q", first.items[0].ClientMsgID, next.items[0].ClientMsgID)
	}
	if changed := next.Updates(first, 1); len(changed) != 1 || changed[0].ClientMsgID != "request-fixture" || changed[0].Facets.Input.Via != proto.InputViaSteer {
		t.Fatalf("existing subscriber did not see the annotation: %+v", changed)
	}
}
