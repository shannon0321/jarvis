package node

import (
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) sendSessions(list []proto.Session) {
	if n.lifecycle != nil {
		if err := n.lifecycle.Inventory(list); err != nil {
			n.logger.Printf("lifecycle inventory: %v", err)
		}
		if p, ok := n.lifecycle.TakePressure(); ok {
			n.logger.Printf("lifecycle: depth=%d peak=%d coalesced=%d dropped=%d", p.Depth, p.Peak, p.Coalesced, p.Dropped)
		}
	}
	peer := n.peer
	if peer == nil {
		return
	}
	obs := n.prefixObserver()
	for i := range list {
		obs.Session(&list[i])
	}
	n.sessionDomain().SendList(peer, list)
}

func init() { nodeRPC(nodeproto.LifecycleRead, (*Node).readLifecycle) }

func (n *Node) readLifecycle(_ context.Context, req proto.LifecycleBatchRequest) (proto.LifecycleBatch, error) {
	if n.lifecycle == nil {
		return proto.LifecycleBatch{}, errors.New("lifecycle journal unavailable")
	}
	return n.lifecycle.Read(req)
}
