package hub

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const startResolutionLimit = 15 * time.Second

// Both deadlines run from admission. Pending starts need only the ID.
// A synchronous start must cover resolution, native startup and cleanup
// (150s) or desktop import and first input (165s), plus the reply.
func startBudget(ack string) time.Duration {
	if ack == assistantwire.StartPending {
		return 15 * time.Second
	}
	return startResolutionLimit + 3*time.Minute
}

// Managers predating ack only returned the fitted parameters. Apply any
// configured type to the final launcher, never to a displaced default.
func (m *Machine) legacyStartAck(params map[string]any) string {
	name, _ := params["launcher"].(string)
	agent, _ := params["agent_type"].(string)
	launcher := proto.Launcher{Name: name, AgentType: agent}
	if agent == "" {
		for _, configured := range m.cfg.Launchers {
			if configured.Name == name && configured.AgentType != "" {
				launcher = configured
				params["agent_type"] = configured.AgentType
				break
			}
		}
	}
	resume, _ := params["resume_session_id"].(string)
	if asked, _ := params["async"].(bool); asked && resume == "" && harnesspolicy.CanStartPending(launcher, m.announces(nodeproto.RuntimeAsyncStart)) {
		return assistantwire.StartPending
	}
	return assistantwire.StartReady
}
