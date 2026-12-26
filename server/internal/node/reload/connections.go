package reload

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Connections coordinates the ordered restart barrier on the resident's live peers.
type Connections struct {
	mu    sync.Mutex
	peers map[*rpc.Peer]peerHooks
}

type peerHooks struct{ disconnect, drain func() }

func (r *Connections) SetPeer(p *rpc.Peer, disconnect, drain func()) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.peers == nil {
		r.peers = map[*rpc.Peer]peerHooks{}
	}
	if disconnect != nil {
		r.peers[p] = peerHooks{disconnect, drain}
	} else {
		delete(r.peers, p)
	}
}

// DrainPeers releases the connection-owned processes once admission has paused.
func (r *Connections) DrainPeers() {
	r.mu.Lock()
	drain := make([]func(), 0, len(r.peers))
	for _, h := range r.peers {
		drain = append(drain, h.drain)
	}
	r.mu.Unlock()
	for _, f := range drain {
		f()
	}
}

func (r *Connections) Announce(ctx context.Context) error {
	for _, peer := range r.peersSnapshot() {
		err := r.exchange(ctx, peer, func() error {
			return peer.NotifyContext(ctx, nodeproto.EventRestarting, map[string]any{})
		})
		if errors.Is(err, rpc.ErrClosed) {
			continue
		}
		if err != nil {
			return err
		}
		// The ordered request fences the announcement and drains manager calls before the old node closes.
		if err := r.exchange(ctx, peer, func() error {
			return peer.Call(ctx, "state.load", map[string]bool{"restart_barrier": true}, nil)
		}); err != nil && !errors.Is(err, rpc.ErrClosed) {
			return err
		}
	}
	return nil
}

// ReportUpdatePreflightFailure lets the manager stop waiting for a replacement while the current node keeps serving.
func (r *Connections) ReportUpdatePreflightFailure(ctx context.Context, id string, err error) {
	failure := proto.NodeUpdatePreflightFailure{ID: id, Error: err.Error()}
	for _, peer := range r.peersSnapshot() {
		// The notification must never stall the reload worker or interrupt the surviving connection.
		go func() {
			send, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = peer.NotifyContext(send, nodeproto.EventUpdatePreflightFailed, failure)
		}()
	}
}

// exchange also bounds an already-started write. Aborting an unconfirmed announcement must close the physical
// connection: a queued or partially written control message must not arrive later and suspend a surviving manager.
func (r *Connections) exchange(ctx context.Context, peer *rpc.Peer, send func() error) error {
	done := make(chan error, 1)
	go func() { done <- send() }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		r.mu.Lock()
		disconnect := r.peers[peer].disconnect
		r.mu.Unlock()
		peer.Close(err)
		if disconnect != nil {
			disconnect()
		}
	}
	return err
}

func (r *Connections) peersSnapshot() []*rpc.Peer {
	r.mu.Lock()
	defer r.mu.Unlock()
	peers := make([]*rpc.Peer, 0, len(r.peers))
	for peer := range r.peers {
		peers = append(peers, peer)
	}
	return peers
}

func (r *Connections) CancelAnnouncement() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, peer := range r.peersSnapshot() {
		_ = r.exchange(ctx, peer, func() error {
			return peer.Call(ctx, "state.load", map[string]bool{"restart_barrier": false}, nil)
		})
	}
}
