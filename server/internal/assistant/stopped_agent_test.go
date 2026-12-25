package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A stopped agent is read-only (node stopped.go, #4754): agent_send resumes it only when its stop allows that
// (agent_resume.go), and an older node's offline row without provenance does not; the refusal points the model at a
// replacement. agent_send with interrupt refuses it before anything is asked or sent; /exit to it is a no-op.
func TestStoppedAgentIsReadOnlyForTheAssistant(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	stopped := boxAgent("stop0001")
	stopped.Status, stopped.State = proto.StatusOffline, ""
	stopped.Capabilities, stopped.ReadOnlyReason = &proto.SessionCapabilities{Read: true, Terminal: true}, "stopped"
	f.setSessions("box", stopped)

	_, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("stop0001", "go on", ""))
	if err == nil || !strings.Contains(err.Error(), "node on box does not offer to resume it") || !strings.Contains(err.Error(), "task_plan with todo_id") {
		t.Fatalf("agent_send to a stopped agent: %v", err)
	}
	if res, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("stop0001", "/exit", "")); err != nil ||
		!strings.Contains(res, "already stopped") {
		t.Fatalf("/exit to a stopped agent: %q %v", res, err)
	}
	args, _ := json.Marshal(map[string]any{"session_id": "stop0001", "text": "go on", "interrupt": true})
	if _, err := s.runTool(ctx, "server", "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), "already stopped") {
		t.Fatalf("an interrupt of a stopped agent: %v", err)
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("sent %q", sent)
	}
}
