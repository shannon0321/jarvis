package node

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestNodeHandleMachineStorageDispatch(t *testing.T) {
	n := &Node{home: t.TempDir()}
	out, err := n.handle(context.Background(), proto.MethodMachineStorage, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("machine.storage failed: %v", err)
	}
	if _, ok := out.(proto.MachineStorageReport); !ok {
		t.Fatalf("unexpected type %T", out)
	}
	if _, err := n.handle(context.Background(), proto.MethodMachineStorageCleanup, json.RawMessage(`{"targets":["/"]}`)); err == nil {
		t.Fatal("expected bad_request for non-allowlisted target via handle")
	}
}
