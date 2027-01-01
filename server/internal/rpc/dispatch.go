package rpc

import (
	"context"
	"encoding/json"
	"sync"
)

// ApplyResult is a Call destination that commits a successful result in
// the caller. Ordered dispatch waits for it before releasing later events.
// The callback must not wait for another ordered message on this peer.
type ApplyResult func(json.RawMessage) error

type pendingCall struct {
	method   string
	reply    chan message
	received bool          // under Peer.mu, independent of ordered delivery
	applied  chan struct{} // released by Call on every return, including cancellation
}

func (p *Peer) beginDispatch(m message) func() {
	if p.BeginDispatch == nil {
		return nil
	}
	return p.BeginDispatch(m.Method, m.Event)
}

func (p *Peer) dispatchRequest(ctx context.Context, m message, done func()) {
	select {
	case <-p.closed:
		p.finishRequest(m.ID)
		if done != nil {
			done()
		}
	default:
		go func() {
			if done != nil {
				defer done()
			}
			p.handle(ctx, m)
		}()
	}
}

// dispatchQueue keeps application callbacks and dependent replies in wire order.
// A reader may look ahead one transport window for independent replies. A full
// queue applies backpressure without dropping messages or starting more workers.
type dispatchQueue struct {
	ready   *sync.Cond
	waiting []delivery
	bytes   int
}

type delivery struct {
	size int
	run  func()
}

func newDispatchQueue() *dispatchQueue {
	return &dispatchQueue{ready: sync.NewCond(new(sync.Mutex))}
}

func (q *dispatchQueue) add(size int, run func()) {
	q.ready.L.Lock()
	defer q.ready.L.Unlock()
	// Use the same byte and entry budgets as transport credit. A single
	// larger, valid message may occupy the window by itself.
	for len(q.waiting) > 0 && (q.bytes+size > windowMax || len(q.waiting) >= maxSentEntries) {
		q.ready.Wait()
	}
	q.bytes += size
	q.waiting = append(q.waiting, delivery{size, run})
	if len(q.waiting) == 1 {
		go q.deliver()
	}
}

func (q *dispatchQueue) deliver() {
	q.ready.L.Lock()
	for len(q.waiting) != 0 {
		next := q.waiting[0]
		q.ready.L.Unlock()
		next.run()
		q.ready.L.Lock()
		q.waiting[0] = delivery{}
		q.waiting = q.waiting[1:]
		q.bytes -= next.size
		q.ready.Signal()
	}
	q.ready.L.Unlock()
}

func (q *dispatchQueue) drain() {
	q.ready.L.Lock()
	defer q.ready.L.Unlock()
	for len(q.waiting) > 0 {
		q.ready.Wait()
	}
}
