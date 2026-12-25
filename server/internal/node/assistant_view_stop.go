package node

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func (n *Node) assistantViewStop(parent context.Context, req sockRequest, in hookInput) any {
	if req.ReportOnly || in.HookEventName != "Stop" || in.AgentID != "" || in.StopHookActive || n.peer == nil || !wire.HasAssistantView(in.LastAssistantMessage) || !n.isAssistantSession(in.SessionID) {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var result assistantwire.ViewCheckResponse
	input := assistantwire.ViewCheckRequest{SessionID: in.SessionID, Message: in.LastAssistantMessage}
	if err := n.peer.Call(ctx, assistantwire.MethodViewCheck, input, &result); err != nil || result.Reason == "" {
		return nil
	}
	return map[string]any{"decision": "block", "reason": result.Reason}
}
