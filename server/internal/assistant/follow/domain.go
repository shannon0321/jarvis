// Package follow owns the subscription shared by channel delivery and execution control.
package follow

import (
	"context"
	"sync"
)

type Key struct{ Machine, Session string }

type subscriber uint8

const (
	Channel subscriber = 1 << iota
	Execution
)

type Domain struct {
	mu        sync.Mutex
	desired   map[Key]subscriber
	flights   map[Key]*bool
	unsettled map[Key]bool
	call      func(context.Context, string, string, bool) error
}

func New(call func(context.Context, string, string, bool) error) *Domain {
	return &Domain{desired: make(map[Key]subscriber), flights: make(map[Key]*bool), unsettled: make(map[Key]bool), call: call}
}

func (d *Domain) Wanted(key Key, reason subscriber) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.desired[key]&reason != 0
}

func (d *Domain) Set(ctx context.Context, key Key, reason subscriber, on bool) error {
	d.mu.Lock()
	prior := d.desired[key]
	next := prior | reason
	if !on {
		next = prior &^ reason
	}
	if next == 0 {
		delete(d.desired, key)
	} else {
		d.desired[key] = next
	}
	want := next != 0
	if (prior != 0) == want && !d.unsettled[key] {
		d.mu.Unlock()
		return nil
	}
	flight := new(bool)
	d.flights[key] = flight
	delete(d.unsettled, key)
	d.mu.Unlock()

	err := d.call(ctx, key.Machine, key.Session, want)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.flights[key] == flight {
		delete(d.flights, key)
		if err != nil {
			d.unsettled[key] = true
		}
	}
	return err
}

// Queue runs the ordered side effects of node events, one at a time. It has a goroutine only while there is work.
type Queue struct {
	mu      sync.Mutex
	next    []func()
	running bool
}

// Put appends fn to the queue. A running function may call it.
func (q *Queue) Put(fn func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next = append(q.next, fn)
	if !q.running {
		q.running = true
		go q.drain()
	}
}

func (q *Queue) drain() {
	for {
		q.mu.Lock()
		if len(q.next) == 0 {
			q.next, q.running = nil, false
			q.mu.Unlock()
			return
		}
		fn := q.next[0]
		q.next = q.next[1:]
		q.mu.Unlock()
		fn()
	}
}
