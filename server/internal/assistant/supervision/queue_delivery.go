package supervision

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type DigestRetirement uint8

const (
	DigestOutboxAck DigestRetirement = iota
	DigestMoot
	DigestAbsorbed
)

// DigestResult distinguishes durable transfer to a relay from delivery.
type DigestResult uint8

const (
	DigestFailed DigestResult = iota
	DigestQueued
	DigestRefused
	DigestDelivered
)

// ConversationDeliveryEffects are the task and relay transactions for delivering one digest.
type ConversationDeliveryEffects[S QueuedSignal[S]] interface {
	PrepareDelivery(string, []S)
	Entry(context.Context, S, bool) (prompts.SuperviseEntry, bool, bool)
	Retire(context.Context, []S, DigestRetirement)
	LedgerSignals([]S) []DeliverySignal
	Restore([]S)
	RecordTold(context.Context, string, []S, []S)
	Durable([]S) bool
	Queued(string, []S) []S
	Send(context.Context, string, []prompts.SuperviseEntry, []S, time.Time, bool) DigestResult
}

// DeliverConversationDigest selects actionable entries, reserves their fingerprints, and confirms receipts
// only after application. The return value reports admission for recipient spacing.
func DeliverConversationDigest[S QueuedSignal[S]](ctx context.Context, d *Domain, to string, list []S, now time.Time, effects ConversationDeliveryEffects[S]) bool {
	if len(list) == 0 {
		return false
	}
	effects.PrepareDelivery(to, list)
	ready := SelectDigest(d, list, "", false, func(g S) (prompts.SuperviseEntry, bool, bool) {
		return effects.Entry(ctx, g, true)
	})
	if len(ready.Retry) > 0 {
		effects.Restore(ready.Retry)
	}
	if len(ready.Moot) != 0 {
		effects.Retire(ctx, ready.Moot, DigestMoot)
		effects.Retire(ctx, ready.Moot, DigestOutboxAck)
	}
	if len(ready.Entries) == 0 {
		return false
	}
	entries, kept := ready.Entries, ready.Kept
	holds := kept
	entries, kept, rollback, err := ReserveDigestEntries(ctx, d, entries, kept, effects.LedgerSignals(kept), now, ConversationDelivery)
	if err != nil {
		d.logf("supervise: deduplication unavailable; retrying: %v", err)
		effects.Restore(kept)
		return false
	}
	if len(entries) == 0 {
		effects.Retire(ctx, holds, DigestOutboxAck) // already covered by the deduplication history
		return false
	}
	delivered := kept
	ackKeys := map[[2]string]string{}
	for _, g := range kept {
		recordRenderedKey(ackKeys, g)
	}
	result := DigestFailed
	defer func() {
		if result == DigestFailed {
			rollback()
			return
		}
		if result == DigestQueued {
			return
		}
		effects.Retire(ctx, holds, DigestOutboxAck)
		if result == DigestRefused {
			// The refusal notification ended this attempt. No run was
			// started and the task still needs its review.
			return
		}
		d.ConfirmDigest(ctx, effects.LedgerSignals(delivered), ackKeys)
		effects.RecordTold(ctx, to, kept, holds)
	}()
	if !effects.Durable(kept) {
		// The initial outbox write failed or the exact stretch was replaced before this delivery. Restore the in-memory
		// retry and let restoreDigest retry persistence first; neither a direct send nor queue admission may be acknowledged.
		effects.Restore(kept)
		return false
	}

	queued := effects.Queued(to, kept)
	if len(queued) > 0 {
		all := MergeQueuedSignals(queued, kept)
		var allEntries []prompts.SuperviseEntry
		for i, g := range all {
			if e, ok, _ := effects.Entry(ctx, g, false); ok {
				all[i] = withRenderedCards(g, e)
				recordRenderedKey(ackKeys, all[i])
				allEntries = append(allEntries, e)
			}
		}
		// A partial render cannot replace the queued delivery or confirm omitted occurrences.
		if len(allEntries) == len(all) {
			result = effects.Send(ctx, to, allEntries, all, now, true)
			if result != DigestFailed {
				delivered = all
				return true
			}
		}
	}
	result = effects.Send(ctx, to, entries, kept, now, false)
	return result != DigestFailed
}

// ConfirmQueuedDigest applies only the exact occurrences carried by the relay.
func ConfirmQueuedDigest[S QueuedSignal[S]](ctx context.Context, d *Domain, to string, list []S, effects ConversationDeliveryEffects[S]) {
	keys := map[[2]string]string{}
	for _, g := range list {
		recordRenderedKey(keys, g)
	}
	d.ConfirmDigest(ctx, effects.LedgerSignals(list), keys)
	effects.RecordTold(ctx, to, list, list)
}

func withRenderedCards[S QueuedSignal[S]](g S, e prompts.SuperviseEntry) S {
	signal := g.SignalValue()
	if signal.NativeWorkerQuestion() {
		signal.Cards = e.Asks
		g = g.WithSignal(signal)
	}
	return g
}

func recordRenderedKey[S QueuedSignal[S]](keys map[[2]string]string, g S) {
	signal := g.SignalValue()
	key, _ := FingerprintKey(signal)
	keys[[2]string{g.QueueID(), signal.Key}] = key
}

// ReadyDigest keeps queue acknowledgment separate from entries retained for rendering.
type ReadyDigest[S QueuedSignal[S]] struct {
	Entries           []prompts.SuperviseEntry
	Kept, Moot, Retry []S
}

// SelectDigest refreshes actionable entries and leaves out what a supervisor Agent is being sent now.
func SelectDigest[S QueuedSignal[S]](d *Domain, list []S, own string, leader bool, inspect func(S) (prompts.SuperviseEntry, bool, bool)) ReadyDigest[S] {
	var selected ReadyDigest[S]
	for _, g := range list {
		e, ok, retry := inspect(g)
		if retry {
			selected.Retry = append(selected.Retry, g)
			continue
		}
		if !ok {
			selected.Moot = append(selected.Moot, g)
			continue
		}
		signal := g.SignalValue()
		if leader {
			e.Own = own != "" && signal.Todo == own
		}
		g = withRenderedCards(g, e)
		if leader && d.DigestInFlight(g.SignalValue()) {
			continue
		}
		selected.Entries = append(selected.Entries, e)
		selected.Kept = append(selected.Kept, g)
	}
	return selected
}

type DigestGroup[S QueuedSignal[S]] struct {
	Signals []S
	Entries []prompts.SuperviseEntry
}

// RecheckQueued groups current, renderable entries by recipient and leaves a delivery unchanged when its route
// cannot yet be resolved.
func RecheckQueued[S QueuedSignal[S]](signals []S, refresh func(S) S, inspect func(S) (prompts.SuperviseEntry, bool, bool), target func(S) string) (map[string]DigestGroup[S], bool) {
	for i, g := range signals {
		signals[i] = refresh(g)
	}
	groups := map[string]DigestGroup[S]{}
	for _, g := range MergeQueuedSignals(nil, signals) {
		e, ok, retry := inspect(g)
		if retry {
			return nil, false
		}
		if !ok {
			continue
		}
		g = withRenderedCards(g, e)
		to := target(g)
		if to == "" {
			return nil, false
		}
		group := groups[to]
		group.Signals = append(group.Signals, g)
		group.Entries = append(group.Entries, e)
		groups[to] = group
	}
	return groups, true
}

// ReserveDigestEntries returns admitted entries and their original occurrences in matching order.
func ReserveDigestEntries[S QueuedSignal[S]](ctx context.Context, d *Domain, entries []prompts.SuperviseEntry, signals []S, carried []DeliverySignal, now time.Time, delivery DigestDelivery) ([]prompts.SuperviseEntry, []S, func(), error) {
	indices, release, err := d.ReserveDigest(ctx, carried, now, delivery)
	if err != nil {
		return nil, signals, nil, err
	}
	var admitted []prompts.SuperviseEntry
	var kept []S
	for _, i := range indices {
		admitted = append(admitted, entries[i])
		kept = append(kept, signals[i])
	}
	return admitted, kept, release, nil
}
