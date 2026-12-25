package claude

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInputPermissionUsesTheLiveWorkersMode(t *testing.T) {
	s := &session{worker: &worker{}, activePermission: proto.ModeDefault,
		row: proto.Session{SessionID: "session", Status: proto.StatusWorking, PermissionMode: proto.ModeBypass}}
	c := &connection{Runtime: &Runtime{sessions: map[string]*session{"session": s}}}
	params := json.RawMessage(`{"session_id":"session"}`)
	got, err := c.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{Mode: proto.ModeDefault}) {
		t.Fatalf("requested mode escaped the worker: %+v %v", got, err)
	}
	s.worker = nil
	got, err = c.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{}) {
		t.Fatalf("exited worker still had authority: %+v %v", got, err)
	}
}
