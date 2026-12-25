package supervision

import (
	"sync"
	"time"
)

// ShortWake is how long an Agent of a parked to-do may be at a turn it began on its own (woke_by_task) before that
// turn is work on the to-do: a look at what the to-do waits for is shorter.
const ShortWake = 2 * time.Minute

// Wake is a turn the Agent of a parked to-do began on its own: its timer fired, or a background command ended.
type Wake struct {
	Todo             string
	ParkedAt         time.Time // the wait it began under
	Started, Stopped time.Time // Stopped is zero while it runs
	Told             bool      // a message was sent to the Agent meanwhile
}

// Look reports that w, which ran under the wait recorded at parkedAt, was only a look: it was short, nothing was said
// to the Agent, the to-do waits as it did, and something brings the Agent back.
func (w Wake) Look(parkedAt time.Time, comesBack bool) bool {
	return comesBack && !w.Told && !w.Stopped.IsZero() && w.Stopped.Sub(w.Started) < ShortWake && w.ParkedAt.Equal(parkedAt)
}

// Wakes are the self-started turns of parked to-dos' Agents that are not decided yet, by Agent session.
type Wakes struct {
	mu sync.Mutex
	m  map[[2]string]Wake
}

// Begin notes that session began turn w. While one of the same wait is still undecided, within the window, it is the
// same stretch: it runs again from where it started (false).
func (b *Wakes) Begin(session [2]string, w Wake) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, ok := b.m[session]; ok && cur.Todo == w.Todo && cur.ParkedAt.Equal(w.ParkedAt) && w.Started.Sub(cur.Started) < ShortWake {
		cur.Stopped = time.Time{}
		b.m[session] = cur
		return false
	}
	if b.m == nil {
		b.m = make(map[[2]string]Wake)
	}
	b.m[session] = w
	return true
}

// Tell notes that a message was sent to session: its undecided turn is no look. False when there is none.
func (b *Wakes) Tell(session [2]string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.m[session]
	if ok {
		w.Told = true
		b.m[session] = w
	}
	return ok
}

// Stop notes that session's turn ended at at.
func (b *Wakes) Stop(session [2]string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if w, ok := b.m[session]; ok && w.Stopped.IsZero() {
		w.Stopped = at
		b.m[session] = w
	}
}

// Get is session's undecided turn.
func (b *Wakes) Get(session [2]string) (Wake, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.m[session]
	return w, ok
}

// Take is Get, and decides it: the caller alone has it.
func (b *Wakes) Take(session [2]string) (Wake, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.m[session]
	delete(b.m, session)
	return w, ok
}
