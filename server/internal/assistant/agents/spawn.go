package agents

import (
	"context"
	"fmt"
	"strings"
)

const maxSpawnText = 1000

// SpawnContract describes a peer's assignment.
type SpawnContract struct {
	Scope       string `json:"scope,omitempty"`
	Deliverable string `json:"deliverable,omitempty"`
}

// SpawnParentTask recovers the authenticated task before the child appears in the task's session inventory.
func (s *Domain) SpawnParentTask(ctx context.Context, ref Ref) (string, error) {
	st := s.getStore()
	if st == nil {
		return "", nil
	}
	spawn, err := st.A2ASpawn(ctx, ref.Machine, ref.Session)
	return spawn.ParentTask, err
}

func spawnContract(scope, deliverable string) (SpawnContract, error) {
	if scope != "" && (len(scope) > maxSpawnText || !a2aValidText(scope)) {
		return SpawnContract{}, fmt.Errorf("%w: scope must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	if deliverable != "" && (len(deliverable) > maxSpawnText || !a2aValidText(deliverable)) {
		return SpawnContract{}, fmt.Errorf("%w: deliverable must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	return SpawnContract{Scope: strings.TrimSpace(scope), Deliverable: strings.TrimSpace(deliverable)}, nil
}
