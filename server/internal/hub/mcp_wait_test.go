package hub

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestMCPWaitReporterUsesCurrentManagerCapability(t *testing.T) {
	h := newTestHub(t)
	var notices bytes.Buffer
	h.bus.current = map[string]*busConn{assistantwire.AssistantID: {
		peer: rpc.New("manager", &notices), presence: busPresence{Capabilities: []string{assistantwire.CapabilityMCPWait}},
	}}
	report := h.mcpWaitReporter(assistantwire.AssistantID, "computer", "77777777-7777-4777-8777-777777777777")
	if report == nil {
		t.Fatal("a capable owning manager did not get a reporter")
	}
	report(proto.MCPWaitApproval)
	var wire struct {
		Event  string               `json:"event"`
		Params devicewire.NodeEvent `json:"params"`
	}
	if err := json.NewDecoder(&notices).Decode(&wire); err != nil {
		t.Fatal(err)
	}
	if wire.Event != devicewire.EventNotify || wire.Params.MachineID != "computer" || wire.Params.Event != proto.EventMCPWait {
		t.Fatalf("relay envelope = %+v", wire)
	}
	var exact map[string]json.RawMessage
	if err := json.Unmarshal(wire.Params.Params, &exact); err != nil || len(exact) != 2 || exact["call_id"] == nil || exact["kind"] == nil {
		t.Fatalf("wait params must contain exactly call_id and kind: %s (%v)", wire.Params.Params, err)
	}
	var update proto.MCPWaitEvent
	if err := json.Unmarshal(wire.Params.Params, &update); err != nil || update.CallID != "77777777-7777-4777-8777-777777777777" || update.Kind != proto.MCPWaitApproval {
		t.Fatalf("wait update = %+v (%v)", update, err)
	}

	for _, callID := range []string{"not-a-uuid", string(bytes.Repeat([]byte{'x'}, 1<<20))} {
		if report := h.mcpWaitReporter(assistantwire.AssistantID, "computer", callID); report != nil {
			t.Fatal("an invalid call id reached the hub's wait relay")
		}
	}

	// A manager can be replaced while the phone call is pending. Its older replacement receives no unknown event.
	h.bus.current = map[string]*busConn{assistantwire.AssistantID: {peer: rpc.New("old-manager", &notices)}}
	report(proto.MCPWaitComputer)
	var extra json.RawMessage
	if err := json.NewDecoder(&notices).Decode(&extra); err == nil {
		t.Fatalf("an older manager received %s", extra)
	}
	if old := h.mcpWaitReporter(assistantwire.AssistantID, "computer", "77777777-7777-4777-8777-777777777778"); old != nil {
		t.Fatal("an older manager must not enable phone wait updates")
	}
}

func TestMCPWaitReporterChecksMachineOwnership(t *testing.T) {
	h := newTestHub(t)
	var notices bytes.Buffer
	h.bus.current = map[string]*busConn{assistantwire.AssistantID: {
		peer: rpc.New("manager", &notices), presence: busPresence{Capabilities: []string{assistantwire.CapabilityMCPWait}},
	}}
	const callID = "99999999-9999-4999-8999-999999999999"
	h.devices.kept = map[string]string{"computer": "other-manager"}
	if report := h.mcpWaitReporter(assistantwire.AssistantID, "computer", callID); report != nil {
		t.Fatal("a manager received a reporter for another manager's machine")
	}

	h.devices.kept["computer"] = assistantwire.AssistantID
	report := h.mcpWaitReporter(assistantwire.AssistantID, "computer", callID)
	if report == nil {
		t.Fatal("the owning manager did not get a reporter")
	}
	report(proto.MCPWaitApproval)
	var first json.RawMessage
	if err := json.NewDecoder(&notices).Decode(&first); err != nil {
		t.Fatalf("the owning manager's relay is missing: %v", err)
	}

	h.devices.kept["computer"] = "other-manager"
	report(proto.MCPWaitComputer)
	var extra json.RawMessage
	if err := json.NewDecoder(&notices).Decode(&extra); err == nil {
		t.Fatalf("an existing reporter followed the machine to another manager: %s", extra)
	}
}
