package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
)

const (
	dispatchSettingKey = agents.DispatchSettingKey
	dispatchKeep       = agents.LegacyDispatchWindow
	dispatchKeepMost   = 200
)

type dispatchTask = agents.DispatchTask
type dispatchBook = agents.DispatchBook

func (s *Service) dispatched(ctx context.Context) ([]dispatchTask, error) {
	st := s.store()
	if st == nil {
		return nil, nil
	}
	return s.dispatch.Legacy(ctx, st.Setting)
}

// canonical is machine's id as the manager keeps it.
func (s *Service) canonical(machine string) string {
	if s.devs != nil {
		return s.devs.Canonical(machine)
	}
	return machine
}

// dispatchWorking treats a recent, still unlisted legacy launch as active during startup.
func (s *Service) dispatchWorking(ctx context.Context, ref agents.Ref, age time.Duration) bool {
	switch s.computerState(ref.Machine).state {
	case standingComputerRemoved, standingComputerOffline:
		return false
	}
	session, found, err := s.sessionNow(ctx, ref.Machine, ref.Session)
	return err == nil && agents.SpawnActive(session, found, age)
}
