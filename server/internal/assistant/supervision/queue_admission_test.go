package supervision

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"
)

type testQueuedSignal Signal

func (g testQueuedSignal) QueueID() string                           { return g.Todo + "|" + g.Kind }
func (g testQueuedSignal) Deliverable() bool                         { return ActiveSignal(g.Kind) }
func (g testQueuedSignal) SignalValue() Signal                       { return Signal(g) }
func (g testQueuedSignal) WithSignal(signal Signal) testQueuedSignal { return testQueuedSignal(signal) }

func TestNewWorkerLossKeepsItsOccurrenceAcrossAdmission(t *testing.T) {
	t.Parallel()
	var queue Queue[testQueuedSignal]
	queue.Init()
	pending := map[string]testQueuedSignal{}
	write := func(update func(map[string]testQueuedSignal)) { update(pending) }
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	g := testQueuedSignal{Todo: "task", Kind: "worker_fault", FaultKind: FaultTaskStalled, Key: "stalled:no_worker", At: at}
	queue.AdmitLocked(nil, g, false, write)
	lost := at.Add(time.Minute)
	g.Session, g.FaultKind, g.Key, g.At = "worker", StallWorkerOffline, "lost", lost
	queue.AdmitLocked(nil, g, false, write)
	g.At = lost.Add(time.Minute)
	queue.AdmitLocked(nil, g, false, write)
	if got := pending[g.QueueID()]; got.Key != g.Key || !got.At.Equal(lost) {
		t.Fatalf("loss = %q at %s, want first observation at %s", got.Key, got.At, lost)
	}
}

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

// News held for a supervisor is not sent to them once its to-do moved on: it is due as news of whoever has it now.
func TestRehomedNewsIsNotHeldForTheOneBefore(t *testing.T) {
	var queue Queue[testQueuedSignal]
	queue.Init()
	until := time.Now().Add(time.Hour)
	held := testQueuedSignal{Todo: "task", Kind: "worker_stopped", Key: "stop", To: "box/s1", BatchTo: "box/s1", BatchUntil: until, NotBefore: until}
	other := held
	other.Todo, other.Key = "kept", "other"
	queue.Pending[held.QueueID()], queue.Pending[other.QueueID()] = held, other
	pending := map[string]testQueuedSignal{held.QueueID(): held, other.QueueID(): other} // the durable outbox holds both
	queue.RehomeLocked("box/s1", "", map[string]bool{"task": true}, func(replay QueueReplay[testQueuedSignal]) {
		replay(pending, nil, nil)
	})
	if got := queue.Pending[held.QueueID()]; got.BatchTo != "" || !got.BatchUntil.IsZero() || !got.NotBefore.IsZero() {
		t.Fatalf("still held for the one before: %+v", got)
	}
	if got := queue.Pending[other.QueueID()]; got.BatchTo != "box/s1" || got.NotBefore.IsZero() {
		t.Fatalf("news that did not move changed: %+v", got)
	}
}

func TestReleasingABatchKeepsHeldSignalsInFlight(t *testing.T) {
	t.Parallel()
	var b Queue[testQueuedSignal]
	b.Init()
	g := testQueuedSignal{Todo: "goal", Kind: MainCloseout, Key: "review", BatchTo: "main"}
	b.Pending[g.QueueID()] = g
	b.releaseBatch(&sync.Mutex{}, "main", nil)
	if len(b.Pending) != 0 || b.InFlight[g.QueueID()].Key != g.Key {
		t.Fatalf("release lost the review: %v", b.InFlight)
	}
}
