package conversation

import (
	"fmt"
	"slices"
	"time"
)

const (
	RelayMaxHops    = 3                // hops from the user's own message; an answer adds none
	relayPairMax    = 20               // messages from one conversation to another …
	relayFromMax    = 30               // … and from one conversation to any (a cost cap: past it they queue, #10400) …
	RelayWindow     = 10 * time.Minute // … in this long
	RelayHopMemory  = time.Hour        // a hop count older than this no longer counts (the user has moved on)
	relayNewMax     = 3                // conversations one conversation opens in RelayWindow …
	relayNewMainMax = 10               // … and the main conversation, the owner's dispatch center
	// Loops are counted as round trips (#10400): two conversations that turn back to each other more than
	// relayRoundsMax times in relayRoundWindow are cut, until the owner speaks in one of them.
	relayRoundsMax   = 6
	relayRoundWindow = time.Hour
	relayQueueMax    = 5     // messages from one conversation to another waiting for the rate; past it a send is refused
	relayNewKey      = "new" // the (from, relayNewKey) pair counts conversation_new
)

// RelayRoute gives the sender's privileges and tells whether a rate-limited message can wait.
type RelayRoute struct {
	FromMain bool // from is the main conversation
	// Quote identifies a verified owner message. Its first relay to each target starts at hop one for free.
	Quote string
	// Queue allows a relay to reserve a future slot in the rate window.
	Queue bool
}

// RelayAdmission gives the hop and rate decision for one send.
type RelayAdmission struct {
	Hop    int
	Answer bool
	Due    time.Time // past the rate: when the window has room for it (zero: it may go now)
	Free   bool      // it carries the owner's words and counted nothing
	Count  int       // the count that put it past the rate, what it counts, and its limit
	What   string
	Limit  int
}

// RelayChain is the queue's recorded request that the sender is working on.
type RelayChain struct {
	Hop  int
	At   time.Time
	From string
}

func (chain RelayChain) next(to string, now time.Time) (int, bool) {
	if chain.At.IsZero() || now.Sub(chain.At) > RelayHopMemory {
		return 1, false
	}
	if chain.From != "" && chain.From == to {
		return chain.Hop, true
	}
	return chain.Hop + 1, false
}

// RelayRates records transient send limits under the same lock as the durable queue.
type RelayRates struct {
	sent                     map[[2]string][]time.Time
	quoted, roundsFrom, woke map[string]time.Time
}

func (b *RelayRates) OwnerSpoke(id string, now time.Time) {
	if b.roundsFrom == nil {
		b.roundsFrom = map[string]time.Time{}
	}
	b.roundsFrom[id] = now
}

func (b *RelayRates) ScheduledWake(id string, now time.Time) bool {
	if at, ok := b.woke[id]; ok && now.Sub(at) < RelayWindow {
		return false
	}
	if b.woke == nil {
		b.woke = map[string]time.Time{}
	}
	b.woke[id] = now
	return true
}

// Admit counts accepted work under the relay queue lock, including a reservation for a future send.
func (b *RelayRates) Admit(r RelayRoute, from, to string, now time.Time, chain RelayChain, waiting func() int) (RelayAdmission, error) {
	if b.sent == nil {
		b.sent = map[[2]string][]time.Time{}
	}
	for k, ts := range b.sent {
		kept := ts[:0]
		for _, t := range ts {
			if now.Sub(t) < max(RelayWindow, relayRoundWindow) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(b.sent, k)
		} else {
			b.sent[k] = kept
		}
	}
	if r.Quote != "" && to != relayNewKey {
		for k, at := range b.quoted {
			if now.Sub(at) > RelayHopMemory {
				delete(b.quoted, k)
			}
		}
		key := to + "|" + r.Quote
		if _, used := b.quoted[key]; !used {
			if b.quoted == nil {
				b.quoted = map[string]time.Time{}
			}
			b.quoted[key] = now
			return RelayAdmission{Hop: 1, Free: true}, nil
		}
	}
	hop, answer := chain.next(to, now)
	if hop > RelayMaxHops {
		if !r.FromMain {
			return RelayAdmission{}, fmt.Errorf("not sent: this would be hop %d from the user's own message (at most %d). Tell the user what you have instead", hop, RelayMaxHops)
		}
		hop = RelayMaxHops
	}
	if to != relayNewKey {
		if n := b.turnsLocked(from, to, now); n > 2*relayRoundsMax {
			return RelayAdmission{}, fmt.Errorf("not sent: this conversation and that one have gone back and forth more than %d times in the last %d minutes (no word from the user in between). Stop the exchange and tell the user where it stands", relayRoundsMax, int(relayRoundWindow.Minutes()))
		}
	}
	var pairTs, fromTs []time.Time
	for k, ts := range b.sent {
		if k[0] != from {
			continue
		}
		for _, t := range ts {
			if now.Sub(t) >= RelayWindow {
				continue // a place counted for later (due) is in the window too
			}
			fromTs = append(fromTs, t)
			if k[1] == to {
				pairTs = append(pairTs, t)
			}
		}
	}
	a := RelayAdmission{Hop: hop, Answer: answer}
	if to == relayNewKey {
		limit := relayNewMax
		if r.FromMain {
			limit = relayNewMainMax
		}
		if len(pairTs) >= limit {
			return RelayAdmission{}, fmt.Errorf("not sent: %d conversations started from this one in the last %d minutes already (at most %d)", len(pairTs), int(RelayWindow.Minutes()), limit)
		}
	} else {
		over := func(ts []time.Time, limit int) time.Time { // when the window has room again; zero: it has now
			if len(ts) < limit {
				return time.Time{}
			}
			slices.SortFunc(ts, time.Time.Compare)
			return ts[len(ts)-limit].Add(RelayWindow)
		}
		due := over(pairTs, relayPairMax)
		a.Count, a.Limit = len(pairTs), relayPairMax
		what := "messages to that conversation"
		if d := over(fromTs, relayFromMax); d.After(due) {
			due = d
			a.Count, a.Limit = len(fromTs), relayFromMax
			what = "messages to other conversations"
		}
		if !due.IsZero() && due.After(now) {
			if !r.Queue {
				return RelayAdmission{}, fmt.Errorf("not sent: %d %s in the last %d minutes already (at most %d)", a.Count, what, int(RelayWindow.Minutes()), a.Limit)
			}
			queued := waiting()
			if queued >= relayQueueMax {
				return RelayAdmission{}, fmt.Errorf("not sent: %d messages to that conversation already wait for the rate (at most %d). Wait for them to go in, or put what you have together in one message", queued, relayQueueMax)
			}
			a.Due, a.What = due, what
		}
	}
	at := now
	if !a.Due.IsZero() {
		at = a.Due // its place in the window is when it goes in
	}
	b.sent[[2]string{from, to}] = append(b.sent[[2]string{from, to}], at)
	return a, nil
}

// turnsLocked is how many times messages between from and to changed direction in relayRoundWindow, since the owner
// last spoke in either, counting the message from → to about to go. A round trip is two turns. Admit does not keep
// messages that carried the owner's words. The caller holds the relay queue lock.
func (b *RelayRates) turnsLocked(from, to string, now time.Time) int {
	since := now.Add(-relayRoundWindow)
	for _, id := range []string{from, to} {
		if at, ok := b.roundsFrom[id]; ok && at.After(since) {
			since = at
		}
	}
	type sent struct {
		at   time.Time
		back bool // to → from
	}
	var all []sent
	for _, t := range b.sent[[2]string{from, to}] {
		if t.After(since) {
			all = append(all, sent{t, false})
		}
	}
	for _, t := range b.sent[[2]string{to, from}] {
		if t.After(since) {
			all = append(all, sent{t, true})
		}
	}
	slices.SortStableFunc(all, func(x, y sent) int { return x.at.Compare(y.at) })
	all = append(all, sent{now, false})
	turns := 0
	for i := 1; i < len(all); i++ {
		if all[i].back != all[i-1].back {
			turns++
		}
	}
	return turns
}
