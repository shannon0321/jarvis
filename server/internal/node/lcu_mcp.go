package node

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/node/computeruse"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) elicitLCU(ctx context.Context, conversation string, params json.RawMessage) (map[string]any, error) {
	if n.peer == nil {
		return map[string]any{"action": "cancel"}, nil
	}
	var out map[string]any
	request := map[string]any{"conversation": conversation, "params": json.RawMessage(params)}
	if callID := mcpwait.CallFrom(ctx); proto.ValidMCPWaitCallID(callID) {
		request["call_id"] = callID
	}
	if err := n.peer.Call(ctx, "computer.elicit", request, &out); err != nil {
		return map[string]any{"action": "cancel"}, nil
	}
	return out, nil
}

func (n *Node) lcuConnectionFor(service *computeruse.Service) *computeruse.Connection {
	n.lcuMu.Lock()
	defer n.lcuMu.Unlock()
	if n.lcuSess == nil {
		n.lcuSess = service.Connect(n.elicitLCU)
	}
	return n.lcuSess
}

// closeLCU ends this connection's LCU process, if one was started.
func (n *Node) closeLCU() {
	n.lcuMu.Lock()
	defer n.lcuMu.Unlock()
	if n.lcuSess != nil {
		n.lcuSess.Close()
	}
}
