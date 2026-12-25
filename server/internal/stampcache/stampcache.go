// Package stampcache keeps answers read from files for callers that ask many times a second (a session list asks
// once per row and is rebuilt every second). Within a period the last answer is given without touching a file. Past
// it, one caller looks at the files, which gives their stamp, and reads them again only when the stamp moved; the
// other callers keep the last answer meanwhile.
package stampcache

import (
	"sync"
	"time"
)

// Clock is the time the period is measured on.
type Clock interface{ Now() time.Time }

// Look looks at a key's files: their stamp, and how to read them when it moved. A nil read means there is nothing to
// read (no file): the answer is the zero value.
type Look[V any] func() (stamp string, read func() (V, error))

// Cache keeps one answer per key.
type Cache[V any] struct {
	clock  Clock
	period time.Duration
	mu     sync.Mutex
	byKey  map[string]*entry[V]
}

type entry[V any] struct {
	at    time.Time // when the files were last looked at
	stamp string
	value V
}

// New is a cache whose answers stand for period.
func New[V any](clock Clock, period time.Duration) *Cache[V] {
	return &Cache[V]{clock: clock, period: period, byKey: map[string]*entry[V]{}}
}

// Get is key's answer. A read that fails keeps the last answer, and is tried again a period later.
func (c *Cache[V]) Get(key string, look Look[V]) V {
	c.mu.Lock()
	e := c.byKey[key]
	if e == nil {
		e = &entry[V]{}
		c.byKey[key] = e
	}
	now := c.clock.Now()
	if !e.at.IsZero() && !now.Before(e.at) && now.Sub(e.at) < c.period {
		defer c.mu.Unlock()
		return e.value
	}
	e.at = now // one caller looks; the others keep the last answer meanwhile
	last, lastStamp := e.value, e.stamp
	c.mu.Unlock()

	stamp, read := look()
	if stamp == lastStamp {
		return last
	}
	var value V
	if read != nil {
		var err error
		if value, err = read(); err != nil {
			return last
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey[key] == e { // not forgotten meanwhile
		e.value, e.stamp = value, stamp
	}
	return value
}

// Forget drops key's answer: the next Get looks at its files at once.
func (c *Cache[V]) Forget(key string) {
	c.mu.Lock()
	delete(c.byKey, key)
	c.mu.Unlock()
}

// Clear forgets every key.
func (c *Cache[V]) Clear() {
	c.mu.Lock()
	clear(c.byKey)
	c.mu.Unlock()
}

// Has reports whether key was asked for since it was last forgotten.
func (c *Cache[V]) Has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.byKey[key]
	return ok
}
