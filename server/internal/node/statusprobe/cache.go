// Package statusprobe shares read-only status checks without holding a
// lock while the helper runs. Only the last requested key stays cached.
package statusprobe

import (
	"context"
	"sync"
	"time"
)

type flight[T any] struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiting int
	at      time.Time
	value   T
}

type Cache[T any] struct {
	mu     sync.Mutex
	ttl    time.Duration
	now    func() time.Time
	active map[string]*flight[T]
	last   string
	cached *flight[T]
}

func New[T any](ttl time.Duration, now func() time.Time) *Cache[T] {
	return &Cache[T]{ttl: ttl, now: now, active: make(map[string]*flight[T])}
}

// Get lets callers leave independently. Only the last departing waiter
// cancels the shared process. An invalidated result is never published.
func (c *Cache[T]) Get(ctx context.Context, key string, probe func(context.Context, string) T) (zero T) {
	if ctx.Err() != nil || key == "" {
		return zero
	}
	now := c.now()
	c.mu.Lock()
	if c.last == key && c.cached != nil && now.Sub(c.cached.at) < c.ttl {
		v := c.cached.value
		c.mu.Unlock()
		return v
	}
	c.last, c.cached = key, nil
	var run context.Context
	f := c.active[key]
	if f == nil {
		f = &flight[T]{done: make(chan struct{})}
		run, f.cancel = context.WithCancel(context.WithoutCancel(ctx))
		c.active[key] = f
	}
	f.waiting++
	c.mu.Unlock()
	if run != nil {
		go func() {
			defer f.cancel()
			v := probe(run, key)
			at := c.now()
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.active[key] != f {
				return
			}
			delete(c.active, key)
			f.value, f.at, f.cancel = v, at, nil // release the original request context
			if c.last == key {
				c.cached = f
			}
			close(f.done)
		}()
	}
	select {
	case <-f.done:
		return f.value
	case <-ctx.Done():
		c.mu.Lock()
		f.waiting--
		stop := f.waiting == 0 && c.active[key] == f
		if stop {
			delete(c.active, key)
		}
		c.mu.Unlock()
		if stop {
			f.cancel()
		}
		return zero
	}
}

// Forget also fences a late answer from before a permission change.
func (c *Cache[T]) Forget() {
	c.mu.Lock()
	c.cached = nil
	active := c.active
	c.active = make(map[string]*flight[T])
	c.mu.Unlock()
	for _, f := range active {
		f.cancel()
		close(f.done)
	}
}
