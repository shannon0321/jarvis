package supervision

import (
	"encoding/json"
	"testing"
	"time"
)

func TestEventReceiptSurvivesLedgerReloadAndRejectsRetiredBinding(t *testing.T) {
	signal := Signal{Todo: "todo-fixture", Kind: "worker_stopped", Machine: "node-a", Session: "worker-a", Key: "turn-1", Detail: "finished"}
	first := Receipt(signal, "lead-a", 1)
	signal.At = time.Unix(600, 0)
	signal.Detail = "presentation changed"
	if replay := Receipt(signal, "lead-a", 1); replay != first {
		t.Fatalf("replay changed the identity: %+v", replay)
	}
	next := Receipt(signal, "lead-a", 2)
	if next.DeliveryID == first.DeliveryID || next.EventID != first.EventID {
		t.Fatalf("new binding did not allocate a distinct delivery: %+v", next)
	}
	var control Control
	control.MarkProcessed("lead-a", 2, []DeliveryReceipt{first})
	if control.Processed(first.EventID) {
		t.Fatal("a retired receipt marked an event handled")
	}
	control.MarkProcessed("lead-a", 2, []DeliveryReceipt{next})
	data, err := json.Marshal(control)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded Control
	if err := json.Unmarshal(data, &reloaded); err != nil {
		t.Fatal(err)
	}
	if !reloaded.Processed(first.EventID) {
		t.Fatal("review receipt was lost")
	}
}

func TestNativeInputCanProveApplicationAfterTheReplyIsLost(t *testing.T) {
	const task = "todo-fixture"
	var runs RunBook
	r := Receipt(Signal{Todo: task, Kind: "worker_stopped", Key: "turn-1"}, "lead-a", 1)
	complete := runs.OfferDelivery("node-a/lead-a", Targets{task: {"worker_stopped"}}, map[string][]DeliveryReceipt{task: {r}})
	runs.NativeApplied("node-a/lead-a", "different-message")
	if got := runs.AppliedReceipts("node-a/lead-a", task); len(got) != 0 {
		t.Fatalf("another input proved application: %+v", got)
	}
	runs.NativeApplied("node-a/lead-a", r.DeliveryID)
	complete(false)
	if got := runs.AppliedReceipts("node-a/lead-a", task); len(got) != 1 || got[0] != r {
		t.Fatalf("the native receipt did not survive reply loss: %+v", got)
	}
}
