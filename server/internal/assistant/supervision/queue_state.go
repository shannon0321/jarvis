package supervision

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// QueuedSignal lets the queue carry the Manager's stored record without changing the relay setting's schema.
type QueuedSignal[S interface{ QueueID() string }] interface {
	QueueID() string
	Deliverable() bool
	SignalValue() Signal
	WithSignal(Signal) S
}

// Queue owns gathered work, recipient spacing and the running digest's reservations. Its caller shares
// the state lock with review transactions that retire or retract signals.
type Queue[S QueuedSignal[S]] struct {
	Pending       map[string]S
	InFlight      map[string]S // claimed by the running digest until delivery or return
	PendingLoadMu sync.Mutex
	PendingLoaded bool
	Sent          map[string]string
	Queued        map[string][]S
	Batch         map[string]time.Time
	BatchInterval time.Duration
	Told          map[string]time.Time
	Timer         *time.Timer
	TimerAt       time.Time
	NoMainSince   time.Time
	NoMainLogged  time.Time
}

func (b *Queue[S]) Init() {
	if b.Pending == nil {
		b.Pending, b.Sent = map[string]S{}, map[string]string{}
	}
	if b.Batch == nil {
		b.Batch = map[string]time.Time{}
	}
}

// ScheduleLocked uses the first signal's current deadline, preserving an earlier armed timer.
func (b *Queue[S]) ScheduleLocked(now time.Time, policy QueueTiming[S], wake func()) {
	b.syncBatchInterval(policy.Batch)
	if wait, ok := WaitForDigest(now, slices.Collect(maps.Values(b.Pending)), policy); ok {
		b.RetryLocked(now, wait, wake)
	}
}

func (b *Queue[S]) RetryLocked(now time.Time, wait time.Duration, wake func()) {
	at := now.Add(wait)
	if b.Timer != nil && !b.TimerAt.After(at) {
		return
	}
	if b.Timer != nil {
		b.Timer.Stop()
	}
	b.TimerAt, b.Timer = at, time.AfterFunc(wait, wake)
}

// QueueTiming supplies the channel's gather clock and immediate-delivery policy.
type QueueTiming[S QueuedSignal[S]] struct {
	Batch, Cooldown time.Duration
	Recheck         time.Duration // how soon what waits for a busy supervisor Agent is looked at again
	Immediate       func(S) bool
	Due             func(S, time.Time) time.Time
}

func (b *Queue[S]) syncBatchInterval(interval time.Duration) {
	if b.BatchInterval > 0 && interval <= 0 {
		clear(b.Batch)
		for id, g := range b.Pending {
			signal := g.SignalValue()
			signal.BatchTo, signal.BatchUntil = "", time.Time{}
			b.Pending[id] = g.WithSignal(signal)
		}
	}
	b.BatchInterval = interval
}

func WaitForDigest[S QueuedSignal[S]](now time.Time, pending []S, p QueueTiming[S]) (time.Duration, bool) {
	var due time.Time
	for _, g := range pending {
		hold := g.SignalValue().BatchUntil
		if p.Batch > 0 && p.Immediate(g) {
			hold = time.Time{}
		}
		at := p.Due(g, hold)
		if due.IsZero() || at.Before(due) {
			due = at
		}
	}
	if due.IsZero() {
		return 0, false
	}
	return max(0, due.Sub(now)), true
}

func batchDeferred[S QueuedSignal[S]](g S, now time.Time, immediate func(S) bool) bool {
	return !immediate(g) && g.SignalValue().BatchUntil.After(now.Add(time.Second))
}

func (b *Queue[S]) GateBatches(order []string, groups map[string][]S, now time.Time, mu sync.Locker, p QueueTiming[S], actsOnCompletion func(string) bool) []string {
	interval, cooldown := p.Batch, p.Cooldown
	if interval <= 0 && cooldown <= 0 {
		return order
	}
	out := make([]string, 0, len(order))
	for _, to := range order {
		list := groups[to]
		immediate := Unspaced(slices.ContainsFunc(list, p.Immediate), slices.ContainsFunc(list, func(g S) bool {
			return g.SignalValue().Completion()
		}), actsOnCompletion(to), interval)
		mu.Lock()
		deadline, told := b.Batch[to], b.Told[to]
		mu.Unlock()
		if !immediate {
			earliest := EarliestAt(list, func(g S) time.Time { return g.SignalValue().At })
			deadline = BatchDeadline(now, deadline, told, interval, cooldown, earliest)
			if deadline.After(now.Add(time.Second)) {
				b.holdBatch(mu, to, deadline, list)
				delete(groups, to)
				continue
			}
		}
		groups[to] = b.releaseBatch(mu, to, list)
		out = append(out, to)
	}
	return out
}

// GateLeaders holds routine news (Signal.Routine) for a supervisor Agent while waits says so (busy or within spacing),
// looking again after every recheck; since is when the earliest held or current signal for this supervisor was raised.
// Urgent news (worker_input, worker_fault, etc.) and retries never wait and take along what waited.
func (b *Queue[S]) GateLeaders(order []LeaderTarget, lists map[LeaderTarget][]S, now time.Time, mu sync.Locker, recheck time.Duration, waits func(to LeaderTarget, since time.Time) bool) []LeaderTarget {
	out := make([]LeaderTarget, 0, len(order))
	for _, ref := range order {
		to, list := ref.Machine+"/"+ref.Session, lists[ref]
		routine := !slices.ContainsFunc(list, func(g S) bool { return !g.SignalValue().Routine() || g.SignalValue().Delivery != nil })
		since := EarliestAt(list, func(g S) time.Time { return g.SignalValue().At })
		mu.Lock()
		for _, g := range b.Pending {
			if sig := g.SignalValue(); sig.BatchTo == to {
				if !sig.At.IsZero() && (since.IsZero() || sig.At.Before(since)) {
					since = sig.At
				}
				if sig.Delivery != nil || !sig.Routine() {
					routine = false
				}
			}
		}
		mu.Unlock()
		if routine && waits(ref, since) {
			mu.Lock()
			b.holdLocked(to, list, func(signal *Signal) { signal.BatchUntil, signal.NotBefore = now.Add(recheck), now.Add(recheck) })
			mu.Unlock()
			continue
		}
		lists[ref] = b.releaseBatch(mu, to, list)
		out = append(out, ref)
	}
	return out
}

func (b *Queue[S]) holdBatch(mu sync.Locker, to string, deadline time.Time, list []S) {
	mu.Lock()
	defer mu.Unlock()
	b.Init()
	b.Batch[to] = deadline
	b.holdLocked(to, list, func(signal *Signal) { signal.BatchUntil = deadline })
}

func (b *Queue[S]) holdLocked(to string, list []S, until func(*Signal)) {
	b.Init()
	for _, g := range list {
		if b.Sent[g.QueueID()] == g.SignalValue().Key {
			delete(b.Sent, g.QueueID())
		}
		if cur, ok := b.Pending[g.QueueID()]; ok {
			g = cur
		}
		signal := g.SignalValue()
		signal.BatchTo = to
		until(&signal)
		b.Pending[g.QueueID()] = g.WithSignal(signal)
	}
}

// claimLocked keeps the entire delivery visible until Dispatch returns,
// including signals added from a held batch during routing.
func (b *Queue[S]) claimLocked(list []S) {
	if b.InFlight == nil {
		b.InFlight = make(map[string]S, len(list))
	}
	for _, g := range list {
		b.InFlight[g.QueueID()] = g
	}
}

func (b *Queue[S]) releaseBatch(mu sync.Locker, to string, current []S) []S {
	mu.Lock()
	defer mu.Unlock()
	var held []S
	for id, g := range b.Pending {
		if g.SignalValue().BatchTo != to {
			continue
		}
		held = append(held, g)
		delete(b.Pending, id)
	}
	delete(b.Batch, to)
	out := MergeQueuedSignals(held, current)
	for i := range out {
		signal := out[i].SignalValue()
		if signal.NotBefore.Equal(signal.BatchUntil) { // a supervisor Agent's hold (GateLeaders)
			signal.NotBefore = time.Time{}
		}
		signal.BatchTo, signal.BatchUntil = "", time.Time{}
		out[i] = out[i].WithSignal(signal)
		b.Sent[out[i].QueueID()] = signal.Key
	}
	b.claimLocked(out)
	return out
}

// MergeQueuedSignals selects the latest occurrence of each signal and combines same-epoch reports.
func MergeQueuedSignals[S QueuedSignal[S]](a, b []S) []S {
	return MergeSignalSlice(a, b, S.SignalValue, func(g Signal) S { var zero S; return zero.WithSignal(g) }, S.Deliverable, S.QueueID)
}

// ToldRecipient advances the spacing clock only for accepted messages. The state lock is held.
func (b *Queue[S]) ToldRecipient(to string, now time.Time) {
	b.Told = KeepLatest(b.Told, to, now)
}

// HasPending reports whether this exact occurrence still needs a send.
func (b *Queue[S]) HasPending(id, key string) bool {
	g, ok := b.Pending[id]
	return ok && g.SignalValue().Key == key
}

// ReceiptSlot identifies one occurrence already queued natively. New work
// may coalesce in the send slot without replacing the receipt it still owes.
func ReceiptSlot(id, key string) string { return stableID("receipt_", id, key) }

// UndeliveredLocked is the signal about todo that has waited longest for a supervisor Agent that could not be told.
func (b *Queue[S]) UndeliveredLocked(todo string) (oldest S, ok bool) {
	for _, g := range b.Pending {
		signal := g.SignalValue()
		if signal.Todo == todo && signal.Delivery != nil && !signal.Delivery.Since.IsZero() && (!ok || signal.Delivery.Since.Before(oldest.SignalValue().Delivery.Since)) {
			oldest, ok = g, true
		}
	}
	return oldest, ok
}

// HeldUntilLocked is when supervisor Agent to may be tried again: the latest retry of what waits for it.
func (b *Queue[S]) HeldUntilLocked(to string) (at time.Time) {
	for _, g := range b.Pending {
		if d := g.SignalValue().Delivery; d != nil && d.To == to && d.Next.After(at) {
			at = d.Next
		}
	}
	return at
}

// EnsureScheduledLocked arms a stranded batch without overriding a delivery retry.
func (b *Queue[S]) EnsureScheduledLocked(now time.Time, schedule func(time.Time)) {
	if b.Timer == nil && len(b.Pending) > 0 {
		schedule(now)
	}
}
