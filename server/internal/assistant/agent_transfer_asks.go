package assistant

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// autoJudgment: signal g is for the supervisor Agent of its to-do to judge, so it waits for one that is starting. A
// request whose parts are all closed needs none started for it.
func (s *Service) autoJudgment(g superviseSignal) bool {
	return !g.SupervisorUp && g.Kind != sigParentCloseout && signalRoute(g) == taskleader.ToSupervisor
}

func signalRoute(g superviseSignal) taskleader.Destination {
	return taskleader.Route(g.Kind, g.Report, g.FaultKind)
}

// moveWorkerQuestions hands the questions about to-do id that from holds to supervisor to, who is told of each. The time
// they have waited stays, and one from passed on already stays where it is.
func (s *Service) moveWorkerQuestions(ctx context.Context, id, from, to string) {
	var cards []proto.Interaction
	s.supervise.routingMu.Lock()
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
		g := superviseSignal{Todo: id, Kind: sigWorkerInput, To: to, Machine: ix.MachineID, Session: ix.SessionID, Key: ix.ID}
		s.clearSent([]superviseSignal{g})
		s.supervise.dedupMu.Lock()
		_ = s.forgetSupervision(ctx, []superviseSignal{g}, "") // told to the one before, not to this one
		s.supervise.dedupMu.Unlock()
		s.signalAsk(id, to, ix)
	}
}

func (s *Service) currentSupervisorSignal(g superviseSignal) superviseSignal {
	if supervision.Signal(g).TaskQuestion() {
		cfg, _ := s.settingsLastGood(context.Background())
		if cfg.Main != "" && slices.ContainsFunc(cfg.Former, func(f FormerMain) bool { return f.SessionID == g.To }) {
			g.To = cfg.Main
		}
		return g
	}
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
	return v.Above != "" && g.To == v.Above && signalRoute(g) == taskleader.ToSupervisor
}
