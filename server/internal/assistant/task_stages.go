package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// taskPlanApproval uses pending plan cards, not the runtime's working status or words. Snapshot all
// active agents: answering one plan does not clear another agent's plan on the same task.
func (s *Service) taskPlanApproval() {
	s.tasks.planApprovalMu.Lock()
	defer s.tasks.planApprovalMu.Unlock()
	plans := map[SessionRef]bool{}
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if !p.claimed && p.ix.Kind == proto.IxPlan {
			plans[SessionRef{MachineID: p.ix.MachineID, SessionID: p.ix.SessionID}] = true
		}
	}
	s.fleet.mu.Unlock()
	todoEdit := s.todos.Edit()
	changed := false
	for _, t := range todoEdit.Entries() {
		pending := false
		for _, a := range t.Agents {
			if a.ReleasedAt == nil && a.DismissedAt == nil && plans[SessionRef{MachineID: a.MachineID, SessionID: a.SessionID}] {
				pending = true
				break
			}
		}
		if t.PlanPending != pending {
			t.PlanPending, changed = pending, true
		}
	}
	todoEdit.Close()
	if changed {
		s.todosChanged(context.Background())
	}
}

// taskStageSessions settles plan approvals and finished worker turns from a machine's session list, and works out the
// stage kind of a task that has none yet. No reply's words move a stage: its Agent's reports do (reports.go).
func (s *Service) taskStageSessions(ctx context.Context, d DeviceSessions) {
	if !s.todosLoaded() {
		return
	}
	s.taskPlanApproval()
	for _, c := range d.Sessions {
		if workerTurnFinished(c) && c.Facets != nil && c.Facets.Turn != nil && !c.Facets.Turn.Open {
			s.workerTurnSettled(ctx, d.MachineID, c)
		}
		if t, ok := s.taskOf(ctx, d.MachineID, c.SessionID); ok && t.StageKind == "" {
			s.restage(ctx, t.ID, nil)
		}
	}
}
