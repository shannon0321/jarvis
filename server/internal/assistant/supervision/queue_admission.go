package supervision

import (
	"context"
	"slices"
	"sync"
	"time"
)

// AdmitLocked coalesces a new occurrence and records which older durable stretches it supersedes.
func (b *Queue[S]) AdmitLocked(old *S, g S, closed bool, update func(func(map[string]S))) bool {
	id := g.QueueID()
	next := g.SignalValue()
	receipt := ReceiptSlot(id, next.Key)
	if _, ok := b.Pending[receipt]; ok {
		return false
	}
	if _, ok := b.InFlight[receipt]; ok {
		return false
	}
	cur, pending := b.Pending[id]
	current := cur.SignalValue()
	if closed || b.Sent[id] == next.Key || next.Kind == MainCloseout && current.Key == next.Key || pending && current.Epoch > next.Epoch {
		return false
	}
	if pending && current.Epoch == next.Epoch {
		if next.Kind != "worker_fault" || current.Key == next.Key {
			next.At = current.At
		}
		if next.Ask == "" {
			next.Ask = current.Ask
		}
		if current.Key == next.Key && (next.Detail == "" || current.Whole) {
			next.Detail, next.Whole, next.ReplyLink = current.Detail, current.Whole, current.ReplyLink // the watch's sight of what an event told already
		}
		if next.Kind == "worker_input" && next.Report != "" && current.Key != next.Key {
			next = JoinReports(current, next) // two questions before the message went: both are asked
		}
		next.BatchTo, next.BatchUntil = current.BatchTo, current.BatchUntil
	}
	if d := current.Delivery; pending && d != nil { // its supervisor still cannot be told, whatever is new
		waits := *d
		if current.Key != next.Key {
			waits.ID, waits.Tries, waits.AwaitingApplication = "", 0, false // another event is another message
		}
		if next.Delivery = &waits; waits.Next.After(next.NotBefore) {
			next.NotBefore = waits.Next
		}
	}
	update(func(pending map[string]S) {
		// sendDigest may already have taken the older stretch out of b.Pending. Its durable outbox entry remains until
		// real delivery or queue admission, so it is the reliable evidence that this different Key replaces an unACKed one.
		if cur, ok := pending[id]; ok {
			previous := cur.SignalValue()
			next.PendingPredecessors = slices.Clone(previous.PendingPredecessors)
			if previous.Key != next.Key && !slices.Contains(next.PendingPredecessors, previous.Key) {
				next.PendingPredecessors = append(next.PendingPredecessors, previous.Key)
			}
		}
		if old != nil {
			id := (*old).QueueID()
			if cur, ok := pending[id]; ok && cur.SignalValue().Key == (*old).SignalValue().Key {
				delete(pending, id)
			}
		}
		pending[id] = g.WithSignal(next)
	})
	b.Pending[id] = g.WithSignal(next)
	return true
}

// RestorePending reconciles the durable relay snapshot once. A newer in-memory admission wins.
// Provisional starts are retracted before taking PendingLoadMu, in the same lock order as receipt replay.
func (b *Queue[S]) RestorePending(ctx context.Context, mu sync.Locker, reconcile func(context.Context) bool,
	read func(context.Context) (map[string]S, bool), retry, schedule func()) {
	loaded := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return b.PendingLoaded
	}
	backoff := func() {
		mu.Lock()
		b.Init()
		retry()
		mu.Unlock()
	}
	if loaded() {
		return
	}
	if !reconcile(ctx) {
		backoff()
		return
	}
	b.PendingLoadMu.Lock()
	defer b.PendingLoadMu.Unlock()
	if loaded() {
		return
	}
	pending, ok := read(ctx)
	if !ok {
		backoff()
		return
	}
	mu.Lock()
	defer mu.Unlock()
	b.Init()
	b.restoreNewerLocked(pending)
	b.PendingLoaded = true
	if len(b.Pending) > 0 {
		schedule()
	}
}

func (b *Queue[S]) restoreNewerLocked(pending map[string]S) {
	for id, g := range pending {
		if _, newer := b.Pending[id]; !newer {
			b.Pending[id] = g
		}
	}
}

func PruneRestoredPending[S QueuedSignal[S]](pending map[string]S, queued []S) {
	AckQueuedPending(pending, queued)
	for id, g := range pending {
		if !g.Deliverable() {
			delete(pending, id)
		}
	}
}

func AckQueuedPending[S QueuedSignal[S]](pending map[string]S, list []S) {
	AckPending(pending, list, S.QueueID, func(g S) string { return g.SignalValue().Key },
		func(g S) []string { return g.SignalValue().PendingPredecessors },
		func(g S, p []string) S {
			signal := g.SignalValue()
			signal.PendingPredecessors = p
			return g.WithSignal(signal)
		})
}

func (b *Queue[S]) ClearSentLocked(list []S) {
	for _, g := range list {
		if b.Sent[g.QueueID()] == g.SignalValue().Key {
			delete(b.Sent, g.QueueID())
		}
	}
}

// RestoreDigestLocked returns an unaccepted digest to the durable outbox without disturbing a newer occurrence.
func (b *Queue[S]) RestoreDigestLocked(list []S, update func(func(map[string]S))) {
	b.ClearSentLocked(list)
	for _, g := range list {
		if cur, ok := b.Pending[g.QueueID()]; !ok || cur.SignalValue().Key == g.SignalValue().Key {
			b.Pending[g.QueueID()] = g
		}
	}
	update(func(pending map[string]S) {
		for _, g := range list {
			signal := g.SignalValue()
			if d := signal.Delivery; d != nil && d.AwaitingApplication {
				// Transfer the exact send to its receipt slot in one durable
				// update. An intervening occurrence retains its own send.
				signal.Delivery = nil
				send := g.WithSignal(signal).QueueID()
				if prior, ok := pending[send]; ok && prior.SignalValue().Key == signal.Key {
					delete(pending, send)
				}
			}
			pending[g.QueueID()] = b.Pending[g.QueueID()]
		}
	})
}

func (b *Queue[S]) SetQueuedLocked(to string, list []S) {
	if len(list) == 0 {
		delete(b.Queued, to)
		return
	}
	if b.Queued == nil {
		b.Queued = map[string][]S{}
	}
	b.Queued[to] = list
}

func (b *Queue[S]) ForgetQueuedLocked(to string, left []S) {
	b.SetQueuedLocked(to, slices.DeleteFunc(slices.Clone(b.Queued[to]), func(g S) bool {
		return slices.ContainsFunc(left, func(l S) bool {
			return l.QueueID() == g.QueueID() && l.SignalValue().Key == g.SignalValue().Key
		})
	}))
}

// StopReporterLocked retires a stopped reporter's signals and regathers other tasks from its mixed digests.
func (b *Queue[S]) StopReporterLocked(ids map[string]bool, update func(func(map[string]S))) int {
	dropped := 0
	var regather []S
	for key, g := range b.Pending {
		if ids[g.SignalValue().Todo] {
			delete(b.Pending, key)
			dropped++
		}
	}
	for to, queue := range b.Queued {
		kept := make([]S, 0, len(queue))
		for _, g := range queue {
			if ids[g.SignalValue().Todo] {
				dropped++
				continue
			}
			kept = append(kept, g)
		}
		if len(kept) == len(queue) {
			continue
		}
		b.SetQueuedLocked(to, nil)
		for _, g := range kept {
			b.Pending[g.QueueID()] = g
			regather = append(regather, g)
		}
	}
	update(func(pending map[string]S) {
		for key, g := range pending {
			if ids[g.SignalValue().Todo] {
				delete(pending, key)
			}
		}
		for _, g := range regather {
			pending[g.QueueID()] = g
		}
	})
	return dropped
}

// QueueReplay updates the pending map in the same durable transaction that removes a relay message.
type QueueReplay[S QueuedSignal[S]] func(pending map[string]S, taken, regather []S) bool

// RehomeLocked regathers a moved digest, preserving newer durable occurrences and stamping explicit recipients.
func (b *Queue[S]) RehomeLocked(old, redirect string, ids map[string]bool, apply func(QueueReplay[S])) []S {
	var memory, remaining []S
	for _, g := range b.Queued[old] {
		if ids[g.SignalValue().Todo] {
			memory = append(memory, g)
		} else {
			remaining = append(remaining, g)
		}
	}
	var replay []S
	apply(func(pending map[string]S, queued, regather []S) bool {
		replay = MergeQueuedSignals(regather, remaining)
		replay = MergeQueuedSignals(replay, queued)
		replay = MergeQueuedSignals(replay, memory)
		// An earlier attempt may have committed replay before its supervisor write.
		for _, g := range pending {
			if ids[g.SignalValue().Todo] {
				replay = MergeQueuedSignals(replay, []S{g})
			}
		}
		dirty := false
		for _, g := range replay {
			id := g.QueueID()
			cur, ok := b.Pending[id]
			if !ok {
				// First-load rehoming precedes normal restore. A newer durable stretch still wins.
				cur, ok = pending[id]
			}
			if !ok {
				cur = g
			}
			signal := cur.SignalValue()
			if redirect != "" && ids[signal.Todo] && signal.To == old {
				signal.To = redirect
				cur = cur.WithSignal(signal)
			}
			if ids[signal.Todo] && signal.BatchTo == old { // held for the one before: it is due as news of the new one
				signal.BatchTo, signal.BatchUntil, signal.NotBefore = "", time.Time{}, time.Time{}
				cur = cur.WithSignal(signal)
			}
			if before, exists := pending[id]; !exists || before.SignalValue().Key != signal.Key || before.SignalValue().To != signal.To {
				dirty = true
			}
			b.Pending[id] = cur
			pending[id] = cur
		}
		return dirty
	})
	if len(memory) > 0 {
		b.SetQueuedLocked(old, nil)
	}
	for _, g := range replay {
		delete(b.Sent, g.QueueID())
	}
	return replay
}

// ClearTaskSignalLocked retires a task-bound signal in the same transaction as its Todo transition.
func (b *Queue[S]) ClearTaskSignalLocked(id string) {
	delete(b.Pending, id)
	delete(b.Sent, id)
}

// Retract withdraws one occurrence and regathers the rest of its mixed delivery. The durable transaction
// runs outside the queue lock. Its snapshot cannot overwrite a newer signal admitted while I/O ran.
func (b *Queue[S]) Retract(mu sync.Locker, g S, apply func(QueueReplay[S]), schedule func()) {
	id, signal := g.QueueID(), g.SignalValue()
	list := []S{g}
	mu.Lock()
	b.Init()
	AckQueuedPending(b.Pending, list)
	b.ClearSentLocked(list)
	for to, queue := range b.Queued {
		if slices.ContainsFunc(queue, func(candidate S) bool {
			other := candidate.SignalValue()
			return other.Todo == signal.Todo && other.Kind == signal.Kind && other.Key == signal.Key
		}) {
			b.SetQueuedLocked(to, nil)
		}
	}
	mu.Unlock()

	replay := map[string]S{}
	apply(func(pending map[string]S, _ []S, regather []S) bool {
		before, had := pending[id]
		beforeLen := len(pending)
		AckQueuedPending(pending, list)
		after, ok := pending[id]
		changed := len(pending) != beforeLen || had && (!ok || !slices.Equal(before.SignalValue().PendingPredecessors, after.SignalValue().PendingPredecessors))
		for _, candidate := range regather {
			id := candidate.QueueID()
			cur, exists := pending[id]
			if !exists {
				cur = candidate
				pending[id] = cur
				changed = true
			}
			replay[id] = cur
		}
		return changed
	})

	mu.Lock()
	defer mu.Unlock()
	b.restoreNewerLocked(replay)
	if len(b.Pending) > 0 {
		schedule()
	}
}

// RegatherLocked preserves a newer in-memory or durable occurrence when a mixed relay message is retired.
func (b *Queue[S]) RegatherLocked(regather []S, update func(func(map[string]S))) {
	update(func(pending map[string]S) {
		for _, g := range regather {
			id := g.QueueID()
			cur, ok := b.Pending[id]
			if !ok {
				cur, ok = pending[id]
			}
			if !ok {
				cur = g
			}
			b.Pending[id], pending[id] = cur, cur
		}
	})
}
