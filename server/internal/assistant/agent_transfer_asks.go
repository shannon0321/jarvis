package assistant

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
)

func (s *Service) autoJudgment(g superviseSignal) bool {
	return !g.SupervisorUp && (g.Kind == sigWorkerStopped || g.Kind == sigWorkerFault || g.Kind == sigCheckDue || nativeWorkerQuestion(g) ||
		g.Kind == sigWorkerInput && g.Report == upReportBlocked) // a worker's own block: its supervisor checks it before Main hears
}

func (s *Service) moveWorkerQuestions(todo, supervisor, _, _ string) {
	s.supervise.routingMu.Lock()
	defer s.supervise.routingMu.Unlock()
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	for _, p := range s.fleet.interactions {
		if !p.claimed && p.route != nil && p.route.todo == todo {
			p.route.to = supervisor
		}
	}
}

func (s *Service) currentSupervisorSignal(g superviseSignal) superviseSignal {
	if g.SupervisorUp || g.Unreachable || g.Kind == taskleader.KindMainCloseout || g.Kind == sigAccepted || g.Kind == sigTodoReady || g.Kind == sigParentCloseout || g.Kind == sigDeliveryUpdate {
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
	if t, ok := s.todoNow(g.Todo); ok && t.Supervision.Assigned() && !s.stampedAbove(t, g) {
		if g.To != t.Supervision.Supervisor {
			g.BatchTo, g.BatchUntil = "", time.Time{}
		}
		g.To = t.Supervision.Supervisor
	}
	return g
}

// stampedAbove reports whether a signal still names the conversation that supervised the to-do before adoption.
func (s *Service) stampedAbove(t Todo, g superviseSignal) bool {
	v := t.Supervision
	return v.Above != "" && g.To == v.Above && taskleader.Route(g.Kind, g.Report) == taskleader.ToSupervisor
}
