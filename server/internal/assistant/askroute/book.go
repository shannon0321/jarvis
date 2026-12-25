// Package askroute keeps the ask routes that must outlive a manager restart: which cards reached the owner through an
// escalation, so that the owner's answer to one becomes its to-do's decision. The rest of a card's route is made again
// from its to-do's supervisor when the card is restored (the assistant's restoreRoute).
package askroute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"
)

// StoreKey is the settings key the escalated cards are kept under.
const StoreKey = "assistant.ask_routes"

const (
	// Keep bounds how long an escalated card is remembered unanswered (it expired, was cancelled or its node went).
	Keep = 48 * time.Hour
	// MaxKept bounds how many are kept: the newest stay.
	MaxKept = 256
)

// Store is the settings store the book is kept in.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// Card is an escalated card: the to-do it belongs to and when it reached the owner.
type Card struct {
	Todo string    `json:"todo"`
	At   time.Time `json:"at"`
}

type state struct {
	Cards map[string]Card `json:"cards,omitempty"` // by interaction id
}

// Book is the escalated cards. A zero Book is ready to use, in memory only until Attach.
type Book struct {
	mu     sync.Mutex
	cards  map[string]Card
	loaded bool
	store  func() Store
	logf   func(string, ...any)
	retry  time.Time  // no new try to load before it
	logged bool       // a corrupt document was logged
	wmu    sync.Mutex // one write at a time, in order
	ver    uint64
	wrote  uint64
}

// Attach keeps b in store (the function may return nil: no store yet). Call it before b is used.
func (b *Book) Attach(store func() Store, logf func(string, ...any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.store, b.logf = store, logf
}

func (b *Book) storage() Store {
	if b.store == nil {
		return nil
	}
	return b.store()
}

func (b *Book) log(format string, args ...any) {
	if b.logf != nil {
		b.logf(format, args...)
	}
}

// load reads the stored cards once, those past Keep dropped; what this process holds already wins. Under mu.
func (b *Book) load(now time.Time) {
	if b.loaded || now.Before(b.retry) {
		return
	}
	st := b.storage()
	if st == nil {
		b.loaded = b.store == nil
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var doc state
	if _, err := st.Setting(ctx, StoreKey, &doc); err != nil {
		var syntax *json.SyntaxError
		var kind *json.UnmarshalTypeError
		if !errors.As(err, &syntax) && !errors.As(err, &kind) && !errors.Is(err, io.ErrUnexpectedEOF) {
			b.log("assistant: ask routes: load: %v", err)
			b.retry = now.Add(30 * time.Second)
			return
		}
		if !b.logged { // a document that does not decode is absent: the next save replaces it
			b.logged = true
			b.log("assistant: ask routes: the stored document does not decode (%v); it is treated as absent and overwritten", err)
		}
		doc = state{}
	}
	if b.cards == nil {
		b.cards = map[string]Card{}
	}
	for id, c := range doc.Cards {
		if _, ok := b.cards[id]; !ok && now.Sub(c.At) <= Keep {
			b.cards[id] = c
		}
	}
	b.loaded = true
}

// prune drops the cards past Keep and those over MaxKept (the oldest). Under mu.
func (b *Book) prune(now time.Time) {
	for id, c := range b.cards {
		if now.Sub(c.At) > Keep {
			delete(b.cards, id)
		}
	}
	if len(b.cards) <= MaxKept {
		return
	}
	ids := make([]string, 0, len(b.cards))
	for id := range b.cards {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y string) int { return b.cards[y].At.Compare(b.cards[x].At) })
	for _, id := range ids[MaxKept:] {
		delete(b.cards, id)
	}
}

// save writes the cards; called with mu not held, after a change.
func (b *Book) save(doc state, ver uint64) {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	st := b.storage()
	if st == nil || ver <= b.wrote {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := st.PutSetting(ctx, StoreKey, doc); err != nil {
		b.log("assistant: ask routes: save: %v", err)
		return
	}
	b.wrote = ver
}

func (b *Book) snapshot() (state, uint64) {
	b.ver++
	return state{Cards: maps(b.cards)}, b.ver
}

func maps(m map[string]Card) map[string]Card {
	out := make(map[string]Card, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Escalate notes that the cards ids of to-do todo reached the owner at now.
func (b *Book) Escalate(todo string, ids []string, now time.Time) {
	if len(ids) == 0 {
		return
	}
	b.mu.Lock()
	b.load(now)
	if b.cards == nil {
		b.cards = map[string]Card{}
	}
	for _, id := range ids {
		b.cards[id] = Card{Todo: todo, At: now}
	}
	b.prune(now)
	doc, ver := b.snapshot()
	loaded := b.loaded
	b.mu.Unlock()
	if loaded { // after a failed load the stored document is not known: writing now would replace it with the new entries alone
		b.save(doc, ver)
	}
}

// Take removes card id from the book and returns it; false when it was not escalated (or is forgotten).
func (b *Book) Take(id string) (Card, bool) {
	b.mu.Lock()
	b.load(time.Now())
	c, ok := b.cards[id]
	if !ok {
		b.mu.Unlock()
		return Card{}, false
	}
	delete(b.cards, id)
	doc, ver := b.snapshot()
	loaded := b.loaded
	b.mu.Unlock()
	if loaded {
		b.save(doc, ver)
	}
	return c, true
}

// Len is how many cards the book holds.
func (b *Book) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(time.Now())
	return len(b.cards)
}
