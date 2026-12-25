// Package keylock gives each key a lock of its own. An entry lives only while someone holds or waits for its lock, so
// a table keyed by session, pane or file does not keep one for everything it ever saw.
package keylock

import "sync"

// Map is a table of locks by key. The zero value is ready.
type Map[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*entry
}

type entry struct {
	mu    sync.Mutex
	users int // who holds it or waits for it, under Map.mu: a later caller shares the entry instead of making a second
}

// Lock waits for key's lock and returns its unlock, to be called once.
func (m *Map[K]) Lock(key K) (unlock func()) {
	e := m.enter(key)
	e.mu.Lock()
	return func() { m.leave(key, e, true) }
}

// TryLock is Lock without the wait: ok is false while another holds it.
func (m *Map[K]) TryLock(key K) (unlock func(), ok bool) {
	e := m.enter(key)
	if !e.mu.TryLock() {
		m.leave(key, e, false)
		return nil, false
	}
	return func() { m.leave(key, e, true) }, true
}

func (m *Map[K]) enter(key K) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[key]
	if e == nil {
		if m.entries == nil {
			m.entries = map[K]*entry{}
		}
		e = &entry{}
		m.entries[key] = e
	}
	e.users++
	return e
}

func (m *Map[K]) leave(key K, e *entry, held bool) {
	if held {
		e.mu.Unlock()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.users--; e.users == 0 {
		delete(m.entries, key)
	}
}
