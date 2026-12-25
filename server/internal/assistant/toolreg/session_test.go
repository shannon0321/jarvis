package toolreg

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCallerResolutionNeverGrantsPermissionToAnotherPayload(t *testing.T) {
	t.Parallel()
	call := NodeCall{SessionID: "physical", Name: "a2a_send", Args: json.RawMessage(`{"text":"original"}`)}
	call.SourcePermission = proto.SourcePermission{At: time.Unix(1, 0), Session: call.SessionID, Generation: "test", Class: "prompting",
		Digest: proto.SourceCallDigest(call.Name, call.Args)}
	resolve := func() (string, bool) { return "public", true }
	if caller := call.ResolveCaller(resolve); caller != "public" || call.SessionID != "physical" {
		t.Fatalf("resolved %q from %q", caller, call.SessionID)
	}
	changed := call
	changed.Args = json.RawMessage(`{"text":"changed"}`)
	changed.Rebind("logical")
	if changed.SourcePermission != (proto.SourcePermission{}) {
		t.Fatal("changed arguments retained the proof")
	}
	call.Assistant = true
	if caller := call.ResolveCaller(resolve); caller != "physical" {
		t.Fatalf("assistant resolved to %q", caller)
	}
	call.Rebind("logical")
	if !call.SourcePermission.Matches("logical", call.Name, call.Args) {
		t.Fatal("matching proof lost its logical session")
	}
}
