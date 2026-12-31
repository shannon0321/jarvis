package supervision

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type digestOutbox struct {
	pending map[string]testQueuedSignal
	sent    []testQueuedSignal
}

func (*digestOutbox) PrepareDelivery(string, []testQueuedSignal) {}
func (*digestOutbox) Entry(_ context.Context, g testQueuedSignal, _ bool) (prompts.SuperviseEntry, bool, bool) {
	return prompts.SuperviseEntry{ID: g.Todo}, g.Todo == "ready", g.Todo == "retry"
}
func (b *digestOutbox) Retire(_ context.Context, list []testQueuedSignal, how DigestRetirement) {
	if how == DigestOutboxAck {
		AckQueuedPending(b.pending, list)
	}
}
func (b *digestOutbox) Restore(list []testQueuedSignal) {
	for _, g := range list {
		b.pending[g.QueueID()] = g
	}
}
func (*digestOutbox) LedgerSignals(list []testQueuedSignal) []DeliverySignal {
	out := make([]DeliverySignal, len(list))
	for i, g := range list {
		out[i] = DeliverySignal{ID: g.QueueID(), Signal: (*Signal)(&list[i])}
	}
	return out
}
func (*digestOutbox) RecordTold(context.Context, string, []testQueuedSignal, []testQueuedSignal) {}
func (*digestOutbox) Durable([]testQueuedSignal) bool                                            { return true }
func (*digestOutbox) Queued(string, []testQueuedSignal) []testQueuedSignal                       { return nil }
func (b *digestOutbox) Send(_ context.Context, _ string, _ []prompts.SuperviseEntry, list []testQueuedSignal, _ time.Time, _ bool) DigestResult {
	b.sent = list
	return DigestDelivered
}

func TestDigestRetrySurvivesOutboxRestore(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	retry := testQueuedSignal{Todo: "retry", Kind: "check_due", Key: "deadline", EventID: "event", PendingPredecessors: []string{"earlier"}}
	ready := testQueuedSignal{Todo: "ready", Kind: "todo_ready", Key: "done"}
	moot := testQueuedSignal{Todo: "closed", Kind: "check_due", Key: "past"}
	for _, name := range []string{"retry alone", "mixed", "duplicate"} {
		t.Run(name, func(t *testing.T) {
			list := []testQueuedSignal{retry, moot}
			b := &digestOutbox{pending: map[string]testQueuedSignal{}}
			d := New(Dependencies{Ledger: &digestLedgerFixture{}, Logf: t.Logf})
			send := func() bool { return DeliverConversationDigest(t.Context(), d, "main", list, now, b) }
			if name != "retry alone" {
				list = append(list, ready)
			}
			b.Restore(list)
			if name == "duplicate" {
				send()
				b.Restore(list)
				b.sent = nil
			}
			if send() != (name == "mixed") || len(b.sent) > 0 && (len(b.sent) != 1 || b.sent[0].Todo != "ready") {
				t.Fatalf("unexpected delivery: %+v", b.sent)
			}
			var restored Queue[testQueuedSignal]
			restored.RestorePending(t.Context(), &sync.Mutex{}, func(context.Context) bool { return true },
				func(context.Context) (map[string]testQueuedSignal, bool) { return b.pending, true }, nil, func() {})
			got := restored.Pending[retry.QueueID()]
			if len(restored.Pending) != 1 || got.EventID != retry.EventID || !slices.Equal(got.PendingPredecessors, retry.PendingPredecessors) {
				t.Fatalf("restored pending: %+v", restored.Pending)
			}
		})
	}
}

func TestDigestAckCannotRetireAnotherEventWithTheSameKey(t *testing.T) {
	t.Parallel()
	g := testQueuedSignal{Todo: "task", Kind: "worker_fault", Key: "same", EventID: "second"}
	prev := g
	prev.EventID = "first"
	pending := map[string]testQueuedSignal{g.QueueID(): g}
	AckQueuedPending(pending, []testQueuedSignal{prev})
	if pending[g.QueueID()].EventID != g.EventID {
		t.Fatal("another occurrence was acknowledged")
	}
}

type waitingDigest struct {
	digestOutbox
	told []testQueuedSignal
}

func (b *waitingDigest) Send(_ context.Context, _ string, _ []prompts.SuperviseEntry, list []testQueuedSignal, _ time.Time, _ bool) DigestResult {
	b.sent = list
	return DigestQueued
}

func (b *waitingDigest) RecordTold(_ context.Context, _ string, list, _ []testQueuedSignal) {
	b.told = append(b.told, list...)
}

func TestQueuedDigestConfirmsOnlyTheAppliedOccurrence(t *testing.T) {
	t.Parallel()
	ledger := &digestLedgerFixture{}
	d := New(Dependencies{Ledger: ledger, Logf: t.Logf})
	b := &waitingDigest{}
	g := testQueuedSignal{Todo: "ready", Kind: "todo_ready", Key: "a"}
	key, _ := FingerprintKey(Signal(g))
	list := []testQueuedSignal{g}
	DeliverConversationDigest(t.Context(), d, "main", list, time.Unix(1, 0), b)
	if len(b.told) != 0 || ledger.fingerprints[key].Key != "a" {
		t.Fatalf("queued message already acknowledged: %v %+v", b.told, ledger.fingerprints)
	}
	ConfirmQueuedDigest(t.Context(), d, "main", b.sent, b)
	if len(b.told) != 1 || b.told[0].Key != "a" || ledger.fingerprints[key].Key != "" {
		t.Fatalf("receipt not applied: %+v %+v", b.told, ledger.fingerprints)
	}
}
