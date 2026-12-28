// Package keylock gives each key a lock of its own. An entry lives only while someone holds or waits for its lock, so
// a table keyed by session, pane or file does not keep one for everything it ever saw.
package keylock

import (
	"context"
	"sync"
)

// Map is a table of locks by key. The zero value is ready.
type Map[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*entry
}

type entry struct {
	ready chan struct{}
	users int // who holds it or waits for it, under Map.mu: a later caller shares the entry instead of making a second
}

// Lock waits for key's lock and returns its unlock, to be called once.
func (m *Map[K]) Lock(key K) (unlock func()) {
	e := m.enter(key)
	<-e.ready
	return func() { m.leave(key, e, true) }
}

// LockContext waits for the key or returns the caller's context error.
func (m *Map[K]) LockContext(ctx context.Context, key K) (func(), error) {
	e := m.enter(key)
	select {
	case <-ctx.Done():
		m.leave(key, e, false)
		return nil, ctx.Err()
	case <-e.ready:
		if err := ctx.Err(); err != nil {
			m.leave(key, e, true)
			return nil, err
		}
		return func() { m.leave(key, e, true) }, nil
	}
}

// TryLock is Lock without the wait: ok is false while another holds it.
func (m *Map[K]) TryLock(key K) (unlock func(), ok bool) {
	e := m.enter(key)
	select {
	case <-e.ready:
		return func() { m.leave(key, e, true) }, true
	default:
		m.leave(key, e, false)
		return nil, false
	}
}

func (m *Map[K]) enter(key K) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[key]
	if e == nil {
		if m.entries == nil {
			m.entries = map[K]*entry{}
		}
		e = &entry{ready: make(chan struct{}, 1)}
		e.ready <- struct{}{}
		m.entries[key] = e
	}
	e.users++
	return e
}

func (m *Map[K]) leave(key K, e *entry, held bool) {
	if held {
		e.ready <- struct{}{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.users--; e.users == 0 {
		delete(m.entries, key)
	}
}
