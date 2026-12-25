package execution

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func AdmitsInput(method string) bool {
	switch method {
	case assistantwire.DeviceSessionSend, assistantwire.DeviceSessionSendOnce, assistantwire.DeviceAssistantSend,
		assistantwire.DeviceAssistantAnswerAgain, assistantwire.DeviceSessionStart,
		proto.MethodSessionSteer, proto.MethodSessionSendUnseen:
		return true
	default:
		return false
	}
}

func Target(params map[string]any) string {
	if id, _ := params["resume_session_id"].(string); id != "" {
		return id
	}
	id, _ := params["session_id"].(string)
	return id
}
