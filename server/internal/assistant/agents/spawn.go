package agents

import (
	"context"
	"fmt"
	"strings"
)

const (
	DefaultSpawnFanout = 4
	maxSpawnFanout     = 16
	maxSpawnText       = 1000
)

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

func spawnContract(scope, deliverable string, fanout *int) (SpawnContract, int, error) {
	if scope != "" && (len(scope) > maxSpawnText || !a2aValidText(scope)) {
		return SpawnContract{}, 0, fmt.Errorf("%w: scope must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	if deliverable != "" && (len(deliverable) > maxSpawnText || !a2aValidText(deliverable)) {
		return SpawnContract{}, 0, fmt.Errorf("%w: deliverable must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	contract := SpawnContract{Scope: strings.TrimSpace(scope), Deliverable: strings.TrimSpace(deliverable)}
	limit := DefaultSpawnFanout
	if fanout != nil {
		if *fanout <= DefaultSpawnFanout || *fanout > maxSpawnFanout {
			return SpawnContract{}, 0, fmt.Errorf("%w: fanout_limit must be between %d and %d", errA2AInvalid, DefaultSpawnFanout+1, maxSpawnFanout)
		}
		limit = *fanout
	}
	return contract, limit, nil
}
