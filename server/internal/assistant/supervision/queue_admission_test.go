package supervision

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
)

type testQueuedSignal Signal

func (g testQueuedSignal) QueueID() string                           { return g.Todo + "|" + g.Kind }
func (g testQueuedSignal) Deliverable() bool                         { return ActiveSignal(g.Kind) }
func (g testQueuedSignal) SignalValue() Signal                       { return Signal(g) }
func (g testQueuedSignal) WithSignal(signal Signal) testQueuedSignal { return testQueuedSignal(signal) }

func TestQueueAdmissionAcknowledgesOnlyTheDeliveredPredecessor(t *testing.T) {
	var queue Queue[testQueuedSignal]
	queue.Init()
	pending := map[string]testQueuedSignal{}
	write := func(update func(map[string]testQueuedSignal)) { update(pending) }
	older := testQueuedSignal{Todo: "task", Kind: "worker_stopped", Key: "old", Epoch: 1}
	newer := older
	newer.Key = "new"
	if !queue.AdmitLocked(nil, older, false, write) {
		t.Fatal("first occurrence was rejected")
	}
	// A digest took the old occurrence out of the gather and has yet to acknowledge it.
	clear(queue.Pending)
	if !queue.AdmitLocked(nil, newer, false, write) {
		t.Fatal("new occurrence was rejected")
	}
	id := newer.QueueID()
	if got := pending[id]; got.Key != "new" || !slices.Equal(got.PendingPredecessors, []string{"old"}) {
		t.Fatalf("new occurrence lost its predecessor: %#v", got)
	}
	AckQueuedPending(pending, []testQueuedSignal{older})
	if got := pending[id]; got.Key != "new" || len(got.PendingPredecessors) != 0 {
		t.Fatalf("old acknowledgment retired the wrong occurrence: %#v", got)
	}
}

func TestQueueRestoreKeepsAdmissionMadeDuringDurableRead(t *testing.T) {
	var queue Queue[testQueuedSignal]
	var mu sync.Mutex
	queued := testQueuedSignal{Todo: "queued", Kind: "worker_stopped", Key: "sent"}
	old := testQueuedSignal{Todo: "pending", Kind: "check_due", Key: "old"}
	newer := old
	newer.Key = "new"
	durable := map[string]testQueuedSignal{queued.QueueID(): queued, old.QueueID(): old}
	reads, schedules := 0, 0
	reconcile := func(context.Context) bool { return true }
	read := func(context.Context) (map[string]testQueuedSignal, bool) {
		reads++
		mu.Lock()
		queue.Init()
		queue.AdmitLocked(nil, newer, false, func(update func(map[string]testQueuedSignal)) {
			update(maps.Clone(durable))
		})
		mu.Unlock()
		PruneRestoredPending(durable, []testQueuedSignal{queued})
		return maps.Clone(durable), true
	}
	retry := func() { t.Fatal("durable read should succeed") }
	schedule := func() { schedules++ }
	queue.RestorePending(t.Context(), &mu, reconcile, read, retry, schedule)
	queue.RestorePending(t.Context(), &mu, reconcile, read, retry, schedule)
	if reads != 1 || schedules != 1 || len(queue.Pending) != 1 || !queue.HasPending(newer.QueueID(), newer.Key) {
		t.Fatalf("restore did not retain only the latest pending occurrence: reads=%d schedules=%d pending=%v", reads, schedules, queue.Pending)
	}
}
