package harness

import (
	"context"
	"errors"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// PeerRef is the connection to the host a built-in driver talks to. In the host it is the one connection the driver
// has for its life. A runner's driver (Live) outlives each connection: PeerRef is then the one serving now, nil
// between two hosts; a notification meanwhile is dropped (the next host lists afresh), and a call whose host went
// away is asked again on the next connection (the host takes a repeat of a card by its id). Its methods have
// rpc.Peer's signatures, so a driver's calls read the same; a nil PeerRef sends nothing.
type PeerRef struct {
	mu   sync.Mutex
	p    *rpc.Peer
	next chan struct{} // closed when the next connection is set
	live bool
}

// SetLive makes calls wait for the next connection when theirs went away.
func (r *PeerRef) SetLive() {
	r.mu.Lock()
	r.live = true
	r.mu.Unlock()
}

// Set makes p the connection serving now.
func (r *PeerRef) Set(p *rpc.Peer) {
	r.mu.Lock()
	r.p = p
	if r.next != nil {
		close(r.next)
	}
	r.next = make(chan struct{})
	r.mu.Unlock()
}

// Clear lets p go when it is still the connection serving.
func (r *PeerRef) Clear(p *rpc.Peer) {
	r.mu.Lock()
	if r.p == p {
		r.p = nil
	}
	r.mu.Unlock()
}

// Peer is the connection serving now; nil between connections.
func (r *PeerRef) Peer() *rpc.Peer {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p
}

func (r *PeerRef) current() (*rpc.Peer, <-chan struct{}, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.next == nil {
		r.next = make(chan struct{})
	}
	return r.p, r.next, r.live
}

// Notify sends a notification on the connection serving now, if any.
func (r *PeerRef) Notify(method string, params any) error {
	if p := r.Peer(); p != nil {
		return p.Notify(method, params)
	}
	return nil
}

// NotifyContext is Notify bounded by ctx.
func (r *PeerRef) NotifyContext(ctx context.Context, method string, params any) error {
	if p := r.Peer(); p != nil {
		return p.NotifyContext(ctx, method, params)
	}
	return nil
}

// Call calls the host. A live driver whose host went away first, or that has none now, calls again on the next
// connection until ctx ends; anything the host answered, an error included, is returned as it is.
func (r *PeerRef) Call(ctx context.Context, method string, params, out any) error {
	if r == nil {
		return rpc.ErrClosed
	}
	for {
		p, next, live := r.current()
		if p != nil {
			err := p.Call(ctx, method, params, out)
			var coded *rpc.Error
			if err == nil || !live || ctx.Err() != nil || errors.As(err, &coded) && coded.Code != "node_gone" {
				return err
			}
		} else if !live {
			return rpc.ErrClosed
		}
		select {
		case <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
