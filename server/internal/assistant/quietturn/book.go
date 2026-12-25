// Package quietturn is the TurnLedger and the push holds. The ledger decides once, at a turn's end, whether the turn is
// shown to the owner or archived (Begin, Effect, End, Stamps); the holds keep which conversations hold their automatic
// pushes while a supervision turn runs, and whether that turn already reached the owner with a card, a notification or
// a question.
package quietturn

import (
	"sync"
	"time"
)

// DefaultMax is how long a push hold lasts when Dependencies.Max is not set.
const DefaultMax = 2 * time.Hour

// The visibilities a turn is stamped with.
const (
	Shown    = "shown"
	Archived = "archived"
)

// OriginSupervision is the origin whose turns are archived when nothing in them reached the owner. Any other origin
// (owner, schedule, relay, wake, system) is shown.
const OriginSupervision = "supervision"

// LateWindow is how long after a turn's end an effect still flips its stamp to shown.
const LateWindow = 10 * time.Minute

// StampsMost bounds the stamps kept per conversation.
const StampsMost = 64

// Stamp is what a turn was given at its end.
type Stamp struct {
	TurnID     string
	Visibility string
}

// Clock tells the time.
type Clock interface{ Now() time.Time }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// Dependencies of New.
type Dependencies struct {
	Clock Clock
	Max   time.Duration
}

// Book is the push holds of all conversations.
type Book struct {
	clock Clock
	max   time.Duration

	mu    sync.Mutex
	held  map[string]time.Time
	shown map[string]bool
	// todos are the to-dos the supervision messages of a hold carried: "" stands for a message that did not say.
	todos map[string]map[string]bool
	// ledger is the turns of each conversation (ledger.go).
	ledger map[string]*turnLog
}

// New makes a book with nothing held.
func New(d Dependencies) *Book {
	b := &Book{clock: d.Clock, max: d.Max, held: map[string]time.Time{}, shown: map[string]bool{}, todos: map[string]map[string]bool{}, ledger: map[string]*turnLog{}}
	if b.clock == nil {
		b.clock = realClock{}
	}
	if b.max <= 0 {
		b.max = DefaultMax
	}
	return b
}

// Hold: a supervision message about the to-dos todos ("" for one that does not say) went into conversation id, so its
// turn's normal finish is not pushed. The to-dos of every message since the hold began are kept (Todo).
func (b *Book) Hold(id string, todos ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, was := b.held[id]; !was {
		b.todos[id] = map[string]bool{}
	}
	for _, t := range todos {
		b.todos[id][t] = true
	}
	b.held[id] = b.clock.Now()
	delete(b.shown, id)
}

// Todo is the one to-do the held conversation id has been told about since its hold began, "" when it is not held, was
// told of none or of several, or of a message that did not say.
func (b *Book) Todo(id string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.todos[id]) != 1 {
		return ""
	}
	for t := range b.todos[id] {
		return t
	}
	return ""
}

// Release: someone else speaks in id. It says whether the conversation was held.
func (b *Book) Release(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, was := b.held[id]
	delete(b.held, id)
	delete(b.shown, id)
	delete(b.todos, id)
	return was
}

// Held: the current turn of conversation id was started by a supervision message.
func (b *Book) Held(id string) bool {
	_, ok := b.HeldSince(id)
	return ok
}

// HeldSince: when the hold of conversation id began.
func (b *Book) HeldSince(id string) (time.Time, bool) {
	if b == nil {
		return time.Time{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.held[id]
	return at, ok
}

// Effect: a card, a notification or a question (kind says which) reached the owner in conversation id. It makes the
// held turn shown, records the effect on the turn the ledger has open, and flips the stamp of a turn that ended within
// LateWindow to shown. It says whether a stamp was flipped.
func (b *Book) Effect(id, kind string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.held[id]; ok {
		b.shown[id] = true
	}
	return b.effectLocked(id, kind)
}

// Shown: the held turn of conversation id already reached the owner (Promote).
func (b *Book) Shown(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shown[id]
}

// HeldIDs lists the held conversations.
func (b *Book) HeldIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.held))
	for id := range b.held {
		out = append(out, id)
	}
	return out
}

// Expire drops the holds older than the maximum. It says whether one went.
func (b *Book) Expire() bool {
	now := b.clock.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := false
	b.pruneLedger(now)
	for id, at := range b.held {
		if now.Sub(at) > b.max {
			delete(b.held, id)
			delete(b.shown, id)
			delete(b.todos, id)
			changed = true
		}
	}
	return changed
}
