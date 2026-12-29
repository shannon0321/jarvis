package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// agentRequest answers the hub's calls of the Agents business (assistantwire/agents.go) with s.
func (b *BusHub) agentRequest(ctx context.Context, s *Service, method string, decode func(any) error) (any, error) {
	switch method {
	case assistantwire.MethodAgentStartParams:
		var p AgentStartParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		ctx, note := withLauncherNote(ctx)
		params, err := s.AgentStartParams(ctx, p)
		if err != nil {
			return nil, err
		}
		ack := assistantwire.StartReady
		resume, _ := params["resume_session_id"].(string)
		if pending, _ := params["async"].(bool); pending && resume == "" {
			ack = assistantwire.StartPending
		}
		return assistantwire.AgentStartReply{Params: params, LauncherNote: *note, Ack: ack}, nil
	default: // MethodAgentResumeParams
		var p AgentResumeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		params, err := s.AgentResumeParams(ctx, p)
		if err != nil {
			return nil, err
		}
		return map[string]any{"params": params}, nil
	}
}
