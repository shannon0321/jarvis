package codex

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInputPermissionUsesTheAcknowledgedTurn(t *testing.T) {
	s := &companionSession{ready: true, turn: "current", permissionTurn: "current", activePermission: proto.ModeDefault,
		row: proto.Session{SessionID: "session", PermissionMode: proto.ModeBypass}}
	r := &Runtime{sessions: map[string]*companionSession{"session": s}}
	params := json.RawMessage(`{"session_id":"session"}`)
	got, err := r.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{Mode: proto.ModeDefault}) {
		t.Fatalf("staged bypass escaped the current turn: %+v %v", got, err)
	}
	if _, allowed := toolApproval(s, "item/commandExecution/requestApproval", CardRequest{}); allowed || s.snapshot().PermissionMode != proto.ModeDefault {
		t.Fatal("a staged grant reached the active command")
	}
	s.turn = "next"
	got, err = r.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{}) {
		t.Fatalf("stale mode escaped the prior turn: %+v %v", got, err)
	}
}

func TestInputPermissionReadsThreadPolicyFromNativeReply(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"}}`, proto.ModeBypass},
		{`{"approvalPolicy":"never","sandbox":"danger-full-access"}`, proto.ModeBypass},
		{`{"approvalPolicy":"never","sandbox":{"type":"readOnly"}}`, harnesspolicy.ModeReadOnly},
		{`{"approvalPolicy":"never","sandbox":{"type":"readOnly","networkAccess":true}}`, ""},
		{`{"approvalPolicy":"never","sandbox":{"type":"read-only","networkAccess":true}}`, ""},
		{`{"approvalPolicy":"untrusted","sandbox":{"type":"readOnly"}}`, proto.ModeDefault},
		{`{"approvalPolicy":"never"}`, ""},
	} {
		var reply threadReply
		if err := json.Unmarshal([]byte(tc.body), &reply); err != nil {
			t.Fatal(err)
		}
		if got := threadPermission(reply); got != tc.want {
			t.Fatalf("%s mode = %q, want %q", tc.body, got, tc.want)
		}
	}
}
