package assistant

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Only work owned by the supervisor waits for its launch.
func (s *Service) autoJudgment(g superviseSignal) bool {
	return !g.SupervisorUp && !g.Unreachable && signalRoute(g) == taskleader.ToSupervisor
}

func signalRoute(g superviseSignal) taskleader.Destination {
	return taskleader.Route(g.Kind, g.Report)
}

// moveWorkerQuestions changes the holder when the task changes supervisor.
func (s *Service) moveWorkerQuestions(ctx context.Context, id, from, to string) {
	var cards []proto.Interaction
	s.supervise.routingMu.Lock()
	to = cmp.Or(s.settings(ctx).mainNow(to), to)
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if r := p.route; r != nil && !p.claimed && !p.told && r.todo == id && r.to == from && from != to {
			r.to = to
			cards = append(cards, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	s.supervise.routingMu.Unlock()
	for _, ix := range cards {
		g := s.askSignal(id, to, ix)
		s.clearSent([]superviseSignal{g})
		s.supervise.dedupMu.Lock()
		_ = s.forgetSupervision(ctx, []superviseSignal{g}, "") // told to the one before, not to this one
		s.supervise.dedupMu.Unlock()
		s.signal(g)
	}
}

func (g superviseSignal) needsPlanner() bool {
	return g.Kind == sigTodoReady || g.FaultKind == taskleader.FaultStartFailed || g.FaultKind == taskleader.FaultStartUnknown
}

func (s *Service) currentSupervisorSignal(g superviseSignal) superviseSignal {
	if g.Kind == sigCheckDue {
		if t, ok := s.todoNow(g.Todo); ok && t.Supervision.Parking().RoomWait() != nil {
			cfg, _ := s.settingsLastGood(context.Background())
			g.To, g.SupervisorUp = cfg.Main, true
			return g
		}
	}
	if supervision.Signal(g).TaskQuestion() {
		cfg, _ := s.settingsLastGood(context.Background())
		g.To = cmp.Or(cfg.mainNow(g.To), g.To)
		return g
	}
	if g.SupervisorUp || g.Unreachable {
		return g
	}
	if nativeWorkerQuestion(g) {
		s.fleet.mu.Lock()
		if p := s.fleet.interactions[g.Key]; p != nil && p.route != nil {
			g.To = p.route.to
		}
		s.fleet.mu.Unlock()
		return g
	}
	if t, ok := s.todoNow(g.Todo); ok {
		to := s.signalSupervisor(t)
		if to == "" {
			return g
		}
		if machine, session, agent := parseLeaderRef(to); agent && g.needsPlanner() {
			ctx := context.Background()
			if canPlan, _ := s.supervisorSessionInstructionTools(ctx, machine, session); !canPlan {
				// The recipient changes. The start occurrence and its retraction key stay the same.
				to = s.settings(ctx).Main
			}
		}
		if g.To != to {
			g.To, g.BatchTo, g.BatchUntil = to, "", time.Time{}
		}
	}
	return g
}

// An assigned piece keeps its own supervisor, including a conversation that
// retained the work because the goal's supervisor cannot run its tier.
func (s *Service) signalSupervisor(t Todo) string {
	if lead, ok := todoSupervisorAgent(t); ok {
		return leaderRef(lead.MachineID, lead.SessionID)
	}
	if ref := supervisorOf(t); ref != "" {
		return ref
	}
	if seat, ok := s.todoNow(s.seatOf(t)); ok {
		if lead, ok := todoSupervisorAgent(seat); ok {
			return leaderRef(lead.MachineID, lead.SessionID)
		}
	}
	return ""
}
