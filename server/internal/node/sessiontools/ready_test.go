package sessiontools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type catalogPeer []proto.Tool

func (p catalogPeer) Call(_ context.Context, _ string, _ any, result any) error {
	data, err := json.Marshal(map[string][]proto.Tool{"tools": p})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func TestSupervisorReadinessUsesTheScopedCatalog(t *testing.T) {
	t.Parallel()
	peer := catalogPeer{{Name: "todo_get"}, {Name: "agent_read"}, {Name: "report_to_supervisor"}, {Name: "task_review"}}
	if err := RequireSupervisorCatalog(t.Context(), peer, "supervisor", false); err != nil {
		t.Fatalf("scoped supervisor catalog was refused: %v", err)
	}
	if err := RequireSupervisorCatalog(t.Context(), peer[:len(peer)-1], "supervisor", false); err == nil {
		t.Fatal("a catalog without task_review was accepted")
	}
}
