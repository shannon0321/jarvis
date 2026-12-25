package agyruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInputPermissionObservesAnExportBeforeTheNextPoll(t *testing.T) {
	t.Parallel()
	r := newTestRuntime(t, RuntimeConfig{Data: t.TempDir()})
	cursor := &turnCursor{Before: 2, PermissionMode: proto.ModeDefault}
	s := row{sessionRow: sessionRow(proto.Session{SessionID: "session", Status: proto.StatusWorking, PermissionMode: proto.ModeBypass})}
	s.ActiveTurn = cursor
	r.sessions["session"] = s
	r.turns["session"] = []*turn{newTurn(&native{conversation: fixtureConversation}, cursor)}
	path := transcriptPath(r.cfg.Data, fixtureConversation, "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	check := func(export, want string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(export), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := r.request(t.Context(), proto.MethodRuntimeInputPermission, json.RawMessage(`{"session_id":"session"}`))
		if err != nil || got != (proto.RuntimeInputPermission{Mode: want}) {
			t.Fatalf("permission = %+v, want %q (err=%v)", got, want, err)
		}
	}
	check(`{"step_index":2,"type":"USER_INPUT"}`, "")
	check(`{"step_index":3,"type":"USER_INPUT"}`, proto.ModeDefault)
}

func TestInputPermissionUsesTheConsumedNativeInput(t *testing.T) {
	s := row{sessionRow: sessionRow(proto.Session{SessionID: "session", Status: proto.StatusWorking, PermissionMode: proto.ModeBypass})}
	s.ActiveTurn = &turnCursor{PermissionMode: proto.ModePlan}
	s.ActiveApplied = true
	r := &Runtime{sessions: map[string]row{"session": s}}
	params := json.RawMessage(`{"session_id":"session"}`)
	got, err := r.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{Mode: proto.ModePlan}) {
		t.Fatalf("staged bypass escaped read-only turn: %+v %v", got, err)
	}
	s.PendingInputs = []*turnCursor{{PermissionMode: proto.ModeBypass}}
	r.sessions["session"] = s
	got, err = r.request(t.Context(), proto.MethodRuntimeInputPermission, params)
	if err != nil || got != (proto.RuntimeInputPermission{}) {
		t.Fatalf("ambiguous native input migrated permissions: %+v %v", got, err)
	}
}
