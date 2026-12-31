package segmentjournal

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"testing"
)

func TestAdmissionSurvivesRestartWithoutInferringAnOutcome(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	op := Operation{Session: "test", Client: "one"}
	grant, err := op.Grant(dir)
	if err != nil {
		t.Fatal(err)
	}
	op.Dispatch = grant.DispatchID
	wrong := op
	wrong.Session = "other"
	if r, err := wrong.Reconcile(dir); err != nil || r != (assistantwire.SegmentReceipt{}) {
		t.Fatalf("foreign grant: %+v %v", r, err)
	}
	if won, err := op.Begin(dir); err != nil || !won {
		t.Fatalf("begin: %t %v", won, err)
	}
	if r, err := op.Reconcile(dir); err != nil || r != (assistantwire.SegmentReceipt{}) {
		t.Fatalf("in flight: %+v %v", r, err)
	}
	want := assistantwire.SegmentReceipt{Refused: true, Code: "busy"}
	if err := op.Finish(dir, want); err != nil {
		t.Fatal(err)
	}
	if won, err := op.Begin(dir); err != nil || won {
		t.Fatalf("replay: %t %v", won, err)
	}
	if r, err := op.Reconcile(dir); err != nil || r != want {
		t.Fatalf("refusal: %+v %v", r, err)
	}
}
