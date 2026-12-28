package turnmodel

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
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

// resultsRead checks what a send of call reads for each result text.
func resultsRead(t *testing.T, name, args string, want map[string]string) {
	t.Helper()
	call := CollaborationCall(&proto.Item{ToolName: name, ToolInput: json.RawMessage(args)})
	if call == nil {
		t.Fatalf("%s %s is no send", name, args)
	}
	for result, status := range want {
		if got := CollaborationResult(*call, &proto.Item{Text: result}); got.Status != status {
			t.Errorf("%s %s, result %q: %s, want %s", name, args, result, got.Status, status)
		}
	}
}

// Saved results of a send inside Persona say it went in many ways, and stay delivered unless they say otherwise.
func TestASendInsidePersonaIsDeliveredUnlessItsResultSaysOtherwise(t *testing.T) {
	t.Parallel()
	results := map[string]string{
		"Stopped Example on box and sent the new instruction. What it did already is not undone.":          "delivered",
		"Updated settings for Example on box (effort: high). No message was sent and no turn was started.": "delivered",
		"Duration: 1.2 s\nSent to Example on box.":                                                         "delivered",
		"Loaded: agent_send. Call them directly.":                                                          "delivered",
		"Something else entirely.":                                                                         "delivered",
		"":                                                                                                 "delivered",
		"Queued for Example on box: it is in the middle of a turn.":                                        "waiting",
		"not sent: 5 messages to that conversation already wait":                                           "failed",
		"The user declined to send it":                                                                     "failed",
		"Example has already stopped: nothing was sent.":                                                   "failed",
	}
	resultsRead(t, "mcp__persona__agent_send", `{"session_id":"codex-peer","text":"Check"}`, results)
	resultsRead(t, "mcp__persona__agent_send", `{"todo_id":"task-example","text":"Check"}`, results)
	resultsRead(t, "mcp__persona__a2a_send", `{"session_id":"codex-peer","text":"Check"}`, results)
}

// A message to an external Agent is delivered only when its answer says so.
func TestASendToAnExternalAgentIsDeliveredOnlyWhenItsAnswerSaysSo(t *testing.T) {
	t.Parallel()
	for _, session := range []string{assistantwire.PeerAddressPrefix + "helper", assistantwire.PeerTaskPrefix + "1"} {
		args := `{"session_id":"` + session + `","text":"Check"}`
		resultsRead(t, "mcp__persona__a2a_send", args, map[string]string{
			"Something else entirely.": "unconfirmed",
			"":                         "unconfirmed",
			`{"session_id":"peer:helper","note":"held"}`:             "unconfirmed",
			"not sent: 5 messages to that conversation already wait": "failed",
			// An answer from before it said delivery reads by its task's state.
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"accepted"}`:                                             "delivered",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"pending"}`:                                              "waiting",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"blocked_dlp","note":"Blocked: remove the key."}`:        "failed",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"failed","error":"the peer refused the task"}`:           "failed",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"cancelled","note":"Withdrawn. cancelled by the owner"}`: "delivered",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"cancelled","note":"delegated before"}`:                  "failed",
			`{"task_id":"xa2a_1","session_id":"peer:helper","state":"a_state_from_a_newer_manager"}`:                         "unconfirmed",
		})
	}
	// A failed send says why in words: the note, else the error, not the answer's JSON.
	call := CollaborationCall(&proto.Item{ToolName: "mcp__persona__a2a_send", ToolInput: json.RawMessage(`{"session_id":"peer:helper","text":"Check"}`)})
	for result, why := range map[string]string{
		`{"task_id":"xa2a_1","session_id":"peer:helper","state":"blocked_dlp","note":"Blocked: remove the key."}`: "Blocked: remove the key.",
		`{"task_id":"xa2a_1","session_id":"peer:helper","state":"failed","error":"the peer refused the task"}`:    "the peer refused the task",
	} {
		if got := CollaborationResult(*call, &proto.Item{Text: result}); got.Error != why {
			t.Errorf("%q: error %q, want %q", result, got.Error, why)
		}
	}
}
