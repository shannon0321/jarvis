package agents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	DefaultSpawnFanout = 4
	maxSpawnFanout     = 16
	maxSpawnText       = 1000
)

// SpawnContract describes a peer's assignment and the optional limit on its managed inputs.
type SpawnContract struct {
	Scope       string `json:"scope,omitempty"`
	Deliverable string `json:"deliverable,omitempty"`
	MaxTurns    int    `json:"max_turns,omitempty"`
}

const ErrSpawnBudgetExhausted a2aError = "the child Agent has used its managed turn budget"

// SpawnParentTask recovers the authenticated task before the child appears in the task's session inventory.
func (s *Domain) SpawnParentTask(ctx context.Context, ref Ref) (string, error) {
	st := s.getStore()
	if st == nil {
		return "", nil
	}
	spawn, err := st.A2ASpawn(ctx, ref.Machine, ref.Session)
	return spawn.ParentTask, err
}

// AdmitSpawnInput reserves a turn for the managed node methods that can submit a new input.
func (s *Domain) AdmitSpawnInput(ctx context.Context, machine, method string, params any) (func(bool), error) {
	fields, _ := params.(map[string]any)
	var session, text string
	switch method {
	case assistantwire.DeviceSessionSend, assistantwire.DeviceSessionSendOnce, proto.MethodSessionSendUnseen, assistantwire.DeviceAssistantSend:
		session, _ = fields["session_id"].(string)
		text, _ = fields["text"].(string)
	case assistantwire.DeviceSessionStart:
		session, _ = fields["resume_session_id"].(string)
		text, _ = fields["prompt"].(string)
	}
	if session == "" || text == "" {
		return nil, nil
	}
	input, _ := fields["client_msg_id"].(string)
	if input == "" {
		input = s.newID()
	}
	return s.AdmitSpawnTurn(ctx, Ref{Machine: machine, Session: session}, input)
}

// AdmitSpawnTurn reserves one managed input. A non-nil finish must be called with whether the input may have reached
// the node. The launch record itself accounts for the opening prompt, before the first input leaves the manager.
func (s *Domain) AdmitSpawnTurn(ctx context.Context, ref Ref, input string) (finish func(bool), err error) {
	st := s.getStore()
	if st == nil {
		return nil, nil
	}
	spawn, err := st.A2ASpawn(ctx, ref.Machine, ref.Session)
	if err != nil || spawn.MaxTurns == 0 || input == a2aDeliveryID(spawn.ID) {
		return nil, err
	}
	if db.CausalFrom(ctx).Trust == "" {
		ctx = db.WithCausal(ctx, spawn.Causal)
	}
	allowed, pending, err := st.A2AReserveSpawnTurn(ctx, spawn.ID, input, spawn.MaxTurns-1)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, fmt.Errorf("%w (%d turns including the opening prompt). Collect its result with a2a_read", ErrSpawnBudgetExhausted, spawn.MaxTurns)
	}
	if !pending {
		return nil, nil
	}
	return func(delivered bool) {
		keep, cancel := s.clock.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := st.A2AFinishSpawnTurn(keep, spawn.ID, input, delivered); err != nil {
			s.logf("A2A spawn turn: settle %s: %v", spawn.ID, err)
		}
	}, nil
}

func spawnContract(scope, deliverable string, turns, fanout *int) (SpawnContract, int, error) {
	if scope != "" && (len(scope) > maxSpawnText || !a2aValidText(scope)) {
		return SpawnContract{}, 0, fmt.Errorf("%w: scope must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	if deliverable != "" && (len(deliverable) > maxSpawnText || !a2aValidText(deliverable)) {
		return SpawnContract{}, 0, fmt.Errorf("%w: deliverable must be text of at most %d bytes", errA2AInvalid, maxSpawnText)
	}
	contract := SpawnContract{Scope: strings.TrimSpace(scope), Deliverable: strings.TrimSpace(deliverable)}
	if turns != nil {
		if *turns < 1 {
			return SpawnContract{}, 0, fmt.Errorf("%w: max_turns must be a positive integer", errA2AInvalid)
		}
		contract.MaxTurns = *turns
	}
	limit := DefaultSpawnFanout
	if fanout != nil {
		if *fanout <= DefaultSpawnFanout || *fanout > maxSpawnFanout {
			return SpawnContract{}, 0, fmt.Errorf("%w: fanout_limit must be between %d and %d", errA2AInvalid, DefaultSpawnFanout+1, maxSpawnFanout)
		}
		limit = *fanout
	}
	return contract, limit, nil
}
