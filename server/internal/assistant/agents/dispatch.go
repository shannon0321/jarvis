package agents

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DispatchSettingKey identifies the legacy saved launch records.
const DispatchSettingKey = "agents.dispatch.tasks"

// LegacyDispatchWindow is the historical retention window used for saved dispatch records.
const LegacyDispatchWindow = 7 * 24 * time.Hour

// DispatchTask is a launch saved in a manager's legacy dispatch settings.
type DispatchTask struct {
	FromMachine string    `json:"from_machine"`
	FromSession string    `json:"from_session"`
	Machine     string    `json:"machine"`
	Session     string    `json:"session"`
	Cwd         string    `json:"cwd,omitempty"`
	Title       string    `json:"title,omitempty"`
	At          time.Time `json:"at"`
}

// DispatchBook serializes admission and caches the legacy dispatch settings after a successful read.
type DispatchBook struct {
	admit  sync.Mutex
	mu     sync.Mutex
	loaded bool
	tasks  []DispatchTask
}

func (b *DispatchBook) Lock() func() {
	b.admit.Lock()
	return b.admit.Unlock
}

func (b *DispatchBook) Legacy(ctx context.Context, setting func(context.Context, string, any) (bool, error)) ([]DispatchTask, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.loaded {
		var tasks []DispatchTask
		if _, err := setting(ctx, DispatchSettingKey, &tasks); err != nil {
			return nil, err
		}
		b.tasks, b.loaded = tasks, true
	}
	return slices.Clone(b.tasks), nil
}

// SpawnActive includes busy or blocked sessions and recently launched sessions awaiting their first snapshot.
func SpawnActive(session proto.Session, found bool, age time.Duration) bool {
	if !found {
		return age < 2*time.Minute
	}
	return session.Status == proto.StatusWorking || session.Status == proto.StatusBlocked || session.Starting ||
		session.BackgroundWorking || len(session.Queued) > 0
}

// CheckSpawnCapacity counts active launches and pending reservations in the parent's shared pool.
func (s *Domain) CheckSpawnCapacity(ctx context.Context, from Ref, parent string, limit int, now time.Time) error {
	started, err := s.started(ctx, from, parent, now.Add(-LegacyDispatchWindow))
	if err != nil {
		return err
	}
	legacy, err := s.admission.Legacy(ctx)
	if err != nil {
		return err
	}
	active := 0
	for _, child := range started {
		if child.Pending || s.admission.Active(ctx, child.Ref, now.Sub(child.At)) {
			active++
		}
	}
	for _, child := range legacy {
		if child.FromMachine == from.Machine && child.FromSession == from.Session &&
			s.admission.Active(ctx, Ref{Machine: child.Machine, Session: child.Session}, now.Sub(child.At)) {
			active++
		}
	}
	if active >= limit {
		return fmt.Errorf("%d child Agents are active (the limit is %d). Reuse a suitable session with a2a_send, wait for a slot, or explicitly raise fanout_limit for this launch", active, limit)
	}
	return nil
}
