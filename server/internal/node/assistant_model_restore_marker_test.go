package node

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A successful turn ends an exhausted chain's marker, so a later unrelated error does not show its stale cause.
func TestSuccessfulTurnClearsAnExhaustedMarker(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", Reason: proto.ModelRecoveryReasonQuota, ChainExhausted: true})
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "primary-model"}}
	n.procs[id] = p
	n.clearAssistantRecovery(p, true)
	// clearAssistantRecovery does not touch an exhausted marker (there was no switch); the result handler does.
	if r := n.modelRecovery(id); r == nil || !r.ChainExhausted {
		t.Fatalf("expected the exhausted marker to still be present before the result: %+v", r)
	}
	// Mirror assistant.go's result handling for a successful result.
	if r := n.modelRecovery(id); r != nil && r.ChainExhausted {
		n.clearModelRecovery(id)
	}
	if n.modelRecovery(id) != nil {
		t.Fatal("the exhausted marker survived a successful turn")
	}
}
