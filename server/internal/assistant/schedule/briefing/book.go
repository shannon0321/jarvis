// Package briefing retains the facts of an occurrence while its conversation delivers them.
package briefing

import (
	"sync"
	"time"
)

const keep = 3 * time.Hour

type Snapshot interface {
	BriefingTime() time.Time
}

type Clock interface {
	Now() time.Time
}

// Run holds the facts captured before sending into the conversation.
type Run[F Snapshot] struct {
	Facts        F
	Label        string
	FallbackOnly bool
}

type delivery[F Snapshot] struct {
	run        *Run[F]
	mirrorTurn string
	pushed     bool
}

type Book[F Snapshot] struct {
	clock    Clock
	mu       sync.Mutex
	tasks    map[string]*Run[F]
	sessions map[string]*delivery[F]
}

func New[F Snapshot](clock Clock) *Book[F] {
	return &Book[F]{clock: clock, tasks: make(map[string]*Run[F]), sessions: make(map[string]*delivery[F])}
}

func (b *Book[F]) Start(id string, facts F, label string, fallbackOnly bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tasks[id] = &Run[F]{Facts: facts, Label: label, FallbackOnly: fallbackOnly}
}

func (b *Book[F]) Attach(id, session string) *Run[F] {
	b.mu.Lock()
	defer b.mu.Unlock()
	run := b.tasks[id]
	if run == nil || session == "" {
		return nil
	}
	delete(b.tasks, id)
	for k, entry := range b.sessions {
		if b.expired(entry.run) {
			delete(b.sessions, k)
		}
	}
	b.sessions[session] = &delivery[F]{run: run}
	return run
}

func (b *Book[F]) ForTask(id string) *Run[F] {
	b.mu.Lock()
	defer b.mu.Unlock()
	run := b.tasks[id]
	if run == nil || b.expired(run) {
		return nil
	}
	return run
}

func (b *Book[F]) ForSession(session string) *Run[F] {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.sessions[session]
	if entry == nil || b.expired(entry.run) {
		return nil
	}
	return entry.run
}

// ClaimMirror reports whether this turn already owns a send, including on replay after expiry.
func (b *Book[F]) ClaimMirror(session, turn string, eligible bool) (*Run[F], bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.sessions[session]
	if entry == nil {
		return nil, false
	}
	if entry.mirrorTurn != "" {
		return nil, entry.mirrorTurn == turn
	}
	if !eligible || entry.run.FallbackOnly || b.expired(entry.run) {
		return nil, false
	}
	entry.mirrorTurn = turn
	return entry.run, false
}

func (b *Book[F]) ClaimPush(session string) *Run[F] {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.sessions[session]
	if entry == nil || entry.run.FallbackOnly || entry.pushed || b.expired(entry.run) {
		return nil
	}
	entry.pushed = true
	return entry.run
}

func (b *Book[F]) expired(run *Run[F]) bool {
	return b.clock.Now().Sub(run.Facts.BriefingTime()) > keep
}
