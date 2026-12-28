package supervision

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

const NoMainLogEvery = time.Hour

// DigestEffects bridges routing to the task repository and to the existing durable transports.
type DigestEffects[S QueuedSignal[S]] interface {
	ConversationDeliveryEffects[S]
	Available(context.Context, string) bool
	WithoutMain(context.Context, S, func(string) bool) bool
	Prepare(context.Context, func(string) bool) DigestRoutes
	DeliverLeader(context.Context, LeaderTarget, []S, time.Time)
	// LeaderWaits: routine news for a supervisor Agent, the first of it raised at since, waits for more.
	LeaderWaits(ctx context.Context, to LeaderTarget, since, now time.Time) bool
	ScheduleLocked(time.Time)
	RetryLocked()
}

// Dispatch gathers one due batch, then routes it without holding the shared review lock.
func (b *Queue[S]) Dispatch(ctx context.Context, d *Domain, mu sync.Locker, machine, main string, p QueueTiming[S], effects DigestEffects[S]) {
	gating := p.Batch > 0 || p.Cooldown > 0 // a recipient's routine signals may be held (gateDigestBatches)
	mu.Lock()
	b.Timer, b.TimerAt = nil, time.Time{}
	b.syncBatchInterval(p.Batch)
	list := slices.Collect(maps.Values(b.Pending))
	now := d.now()
	if wait, ok := WaitForDigest(now, list, p); !ok || wait > 0 {
		if ok {
			effects.ScheduleLocked(now)
		}
		mu.Unlock()
		return
	}
	list = slices.DeleteFunc(list, func(g S) bool {
		return g.SignalValue().NotBefore.After(now.Add(time.Second)) || gating && batchDeferred(g, now, p.Immediate)
	})
	if len(list) == 0 {
		effects.ScheduleLocked(now)
		mu.Unlock()
		return
	}
	mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	gone := map[string]bool{} // conversations other than the main one that cannot be told now, as this digest found them
	there := func(to string) bool {
		if _, seen := gone[to]; !seen {
			gone[to] = !effects.Available(ctx, to)
		}
		return !gone[to]
	}
	// What waits for a main conversation: everything while there is no machine (the hub's hello while the bus is down);
	// while no main conversation is set, only what the conversation that dispatched its task cannot be told either
	// (#10126): the rest goes there now.
	waits := map[string]bool{}
	for _, g := range list {
		if g.Deliverable() && (machine == "" || main == "" && !effects.WithoutMain(ctx, g, there)) {
			waits[g.QueueID()] = true
		}
	}
	if len(waits) > 0 {
		// Nowhere to tell them now. They stay pending and untold, and go out on a later try (#5420).
		// Said once when it starts and then hourly: the watch's next pass tries again, and logging each try filled
		// the hub's log with a line every 30 seconds while the main conversation was away. What went out meanwhile
		// is not counted: only what still waits keeps this going.
		mu.Lock()
		first := b.NoMainSince.IsZero()
		if first {
			b.NoMainSince = now
		}
		logIt := first || now.Sub(b.NoMainLogged) >= NoMainLogEvery
		if logIt {
			b.NoMainLogged = now
		}
		since, waiting := now.Sub(b.NoMainSince), len(waits)
		effects.RetryLocked()
		mu.Unlock()
		switch {
		case first:
			d.logf("supervise: no main conversation; %d signal(s) wait for one", waiting)
		case logIt:
			d.logf("supervise: still no main conversation after %s; %d signal(s) waiting", since.Round(time.Second), waiting)
		}
		if len(waits) == len(list) {
			return
		}
	} else {
		mu.Lock()
		away := b.NoMainSince
		b.NoMainSince, b.NoMainLogged = time.Time{}, time.Time{}
		mu.Unlock()
		switch {
		case away.IsZero():
		case main != "":
			d.logf("supervise: main conversation found after %s; telling what waited", now.Sub(away).Round(time.Second))
		default:
			d.logf("supervise: what waited %s goes to the conversations that dispatched it", now.Sub(away).Round(time.Second))
		}
	}
	mu.Lock()
	held := map[string]S{}
	list = slices.DeleteFunc(slices.AppendSeq(list[:0], maps.Values(b.Pending)), func(g S) bool {
		if waits[g.QueueID()] || g.SignalValue().NotBefore.After(now.Add(time.Second)) || gating && batchDeferred(g, now, p.Immediate) {
			held[g.QueueID()] = g
			return true
		}
		return false
	})
	if len(list) == 0 {
		if len(held) > 0 {
			effects.ScheduleLocked(now)
		}
		mu.Unlock()
		return
	}
	b.Pending, b.InFlightUrgent = held, UrgentTodoSet(list, func(g S) (string, string) { signal := g.SignalValue(); return signal.Todo, signal.Kind })
	defer func() { mu.Lock(); b.InFlightUrgent = nil; mu.Unlock() }()
	mu.Unlock()
	var retired []S
	list = slices.DeleteFunc(list, func(g S) bool {
		if g.Deliverable() {
			return false
		}
		retired = append(retired, g)
		return true
	})
	effects.Retire(ctx, retired, DigestOutboxAck)
	retired = retired[:0]
	if gating {
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			b.EnsureScheduledLocked(d.now(), effects.ScheduleLocked)
		}() // an early return must not strand another batch or override delivery backoff
	}

	if len(list) == 0 {
		return
	}

	groups := map[string][]S{}
	var order []string
	leaders := map[LeaderTarget][]S{}
	var leaderOrder []LeaderTarget
	var wait []S     // with no main conversation, what nobody else can be told either (routeTo)
	var absorbed []S // those that wake nobody (taskleader.Absorbed, DigestRoutes.Settled)
	routes := effects.Prepare(ctx, there)
	mu.Lock()
	for _, g := range list {
		b.Sent[g.QueueID()] = g.SignalValue().Key
	}
	mu.Unlock()
	for _, g := range list {
		dispatch := DispatchDigestSignal(ctx, g.SignalValue(), now, routes)
		g = g.WithSignal(dispatch.Signal)
		switch dispatch.Disposition {
		case DigestWait:
			wait = append(wait, g)
		case DigestRetry:
			effects.Restore([]S{g})
		case DigestRetire:
			retired = append(retired, g)
		case DigestAbsorb:
			absorbed = append(absorbed, g)
		case DigestLeader:
			if _, seen := leaders[dispatch.Leader]; !seen {
				leaderOrder = append(leaderOrder, dispatch.Leader)
			}
			leaders[dispatch.Leader] = append(leaders[dispatch.Leader], g)
		case DigestConversation:
			to := dispatch.To
			if _, ok := groups[to]; !ok {
				order = append(order, to)
			}
			if g.SignalValue().NativeWorkerQuestion() || g.SignalValue().Kind == "check_due" {
				groups[to] = MergeQueuedSignals(groups[to], []S{g})
			} else {
				groups[to] = append(groups[to], g)
			}
		}
	}
	if len(retired) > 0 {
		effects.Retire(ctx, retired, DigestOutboxAck)
	}
	if len(absorbed) > 0 { // handled: nobody is told, and they are not told again
		effects.Retire(ctx, absorbed, DigestAbsorbed)
		d.logf("supervise: %d signal(s) wake nobody: a supervisor Agent runs their to-dos, or the next main conversation is told with them", len(absorbed))
	}
	if gating { // each conversation's own spacing; the main conversation hears a completion report at once
		order = b.GateBatches(order, groups, now, mu, p, func(to string) bool { return to == main })
		mu.Lock()
		effects.ScheduleLocked(now)
		mu.Unlock()
	}
	if told := b.GateLeaders(leaderOrder, leaders, now, mu, p.Recheck, func(to LeaderTarget, since time.Time) bool {
		return effects.LeaderWaits(ctx, to, since, now)
	}); len(told) < len(leaderOrder) {
		leaderOrder = told
		mu.Lock()
		effects.ScheduleLocked(now)
		mu.Unlock()
	}
	for _, ref := range leaderOrder {
		effects.DeliverLeader(ctx, ref, leaders[ref], now)
	}
	for _, to := range order {
		list := groups[to]
		// Only separate signals that can join a running Main turn. Checks
		// and faults travel with the review in a single between-turn digest.
		var concurrent []S
		if to == main && slices.ContainsFunc(list, func(g S) bool { return g.SignalValue().NeedsReview() }) {
			list = slices.DeleteFunc(list, func(g S) bool {
				if !g.SignalValue().CanJoinTurn() {
					return false
				}
				concurrent = append(concurrent, g)
				return true
			})
		}
		for _, batch := range [][]S{concurrent, list} {
			if DeliverConversationDigest(ctx, d, to, batch, now, effects) {
				mu.Lock()
				b.ToldRecipient(to, now)
				mu.Unlock()
			}
		}
	}
	if len(wait) > 0 {
		effects.Restore(wait)
	}
}
