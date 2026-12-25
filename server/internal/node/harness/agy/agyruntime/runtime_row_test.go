package agyruntime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRuntimeRowKeepsNativeReferenceAndWindow(t *testing.T) {
	id := "11111111-2222-4333-8444-555555555555"
	at := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	before := row{
		sessionRow: sessionRow{SessionID: "agy-" + id, Status: proto.StatusBlocked, Archived: true, StartedByPersona: true},
		nativeRow:  nativeRow{Conversation: id, Window: 900000},
	}
	before.SetStartedAt(at)
	body, err := json.Marshal(map[string]row{before.SessionID: before})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]row
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	after := decoded[before.SessionID]
	session := proto.Session(after.sessionRow)
	if after.Conversation != id || after.Window != 900000 || after.Status != proto.StatusBlocked ||
		!after.StartedByPersona || !after.Archived || !session.StartedAt().Equal(at) {
		t.Fatalf("reload lost native or Persona session metadata: %s", body)
	}
}

// A session Persona started says it takes a message while a turn runs: the message goes into the running cascade
// (TestBusyNativeSendDeliversWithoutWaitingForIdle), not refused or held back for the turn's end. Its language server
// opens with the session's tool ticket, so it has Persona's MCP tools.
func TestAPersonaStartedRowTakesInputWhileItWorks(t *testing.T) {
	listed := row{sessionRow: sessionRow{SessionID: "agy-" + fixtureCascade, Status: proto.StatusWorking, StartedByPersona: true,
		Capabilities: &proto.SessionCapabilities{Read: true, Send: true}}}.forList()
	if listed.Capabilities == nil || listed.Capabilities.Harness == nil ||
		listed.Capabilities.Harness.SendWhileBusy != proto.SendWhileBusyNativeQueue || !listed.Capabilities.Harness.PersonaMcp {
		t.Fatalf("listed capabilities = %+v", listed.Capabilities)
	}
}

func TestNativePendingInputsPreserveOrderAndReadLegacyRows(t *testing.T) {
	t.Parallel()
	var old row
	if err := json.Unmarshal([]byte(`{"native_pending_input":{"client_msg_id":"first","before":10}}`), &old); err != nil {
		t.Fatal(err)
	}
	if len(old.PendingInputs) != 1 || old.PendingInputs[0].ClientMessage != "first" {
		t.Fatalf("legacy pending input was lost: %+v", old.PendingInputs)
	}
	old.PendingInputs = append(old.PendingInputs, &turnCursor{ClientMessage: "second", Before: 11})
	saved, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	var predecessor struct {
		Pending *turnCursor `json:"native_pending_input"`
	}
	if err := json.Unmarshal(saved, &predecessor); err != nil || predecessor.Pending == nil || predecessor.Pending.ClientMessage != "first" {
		t.Fatalf("first pending input missing for predecessor: %s (%v)", saved, err)
	}
	var restored row
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.PendingInputs) != 2 || restored.PendingInputs[0].ClientMessage != "first" ||
		restored.PendingInputs[1].ClientMessage != "second" {
		t.Fatal("recovery changed the pending input order")
	}
	if restored.forList().firstPending() != nil {
		t.Fatal("runtime cursor escaped into the shared list")
	}
}
