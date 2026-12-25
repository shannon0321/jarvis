package turnmodel

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCollaborationRecognizesLegacyStartsAndSupervisorMessages(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, tool, args, result, kind, state, input string
	}{
		{"create", "mcp__persona__agent_create", `{"prompt":"Review the patch"}`,
			"Started on Example in /work: session codex-peer, a task of this conversation.", "create", "started", ""},
		{"legacy start", "mcp__persona__agent_start", `{"prompt":"Review the patch"}`,
			"Started on Example in /work: session codex-peer, a task of this conversation.", "create", "started", ""},
		{"supervisor send by to-do", "mcp__persona__agent_send", `{"todo_id":"task-example","text":"Continue the review"}`,
			"Worker: sent.\nPersona delivery: {\"machine_id\":\"example\",\"session_id\":\"codex-peer\",\"at\":\"input:received-1\",\"delivery\":\"waiting\"}.", "send", "waiting", "received-1"},
		{"native reply", "interaction_answer", `{"session_id":"codex-peer","answers":{"Proceed?":"Yes"}}`,
			"Answered.\nPersona delivery: {\"machine_id\":\"example\",\"session_id\":\"codex-peer\",\"delivery\":\"delivered\"}", "send", "delivered", ""},
		{"shell invocation", "Bash", `{"command":"/usr/bin/personad tool a2a_send '{\"session_id\":\"codex-peer\",\"text\":\"Check a; b | c\"}'"}`,
			`{"session_id":"codex-peer","input_id":"received-2","delivery":"delivered"}`, "send", "delivered", "received-2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			call := CollaborationCall(&proto.Item{ToolName: test.tool, ToolInput: json.RawMessage(test.args)})
			if call == nil || call.Kind != test.kind || call.Text == "" {
				t.Fatalf("call = %+v", call)
			}
			result := CollaborationResult(*call, &proto.Item{Text: test.result})
			if result.TargetSessionID != "codex-peer" || result.Status != test.state || result.InputID != test.input {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}
