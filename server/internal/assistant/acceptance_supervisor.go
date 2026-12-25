package assistant

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
)

// supervisorVerified says supervised task t was closed accepted with its evidence checked, and the owner was not asked
// to look themselves: its supervisor (the main conversation or a leader) did so with task_review accepted and no
// user_check, or a legacy done judge's spot check did (before #5732) on anything but a big feature (high priority,
// #3205), which the owner tries. What it asked the owner is then passed for them, not left for them (#3240). A task with
// no supervisor still asks; so does a big feature's "Please verify" (verifyBySupervisor).
func supervisorVerified(t Todo) bool {
	v := t.Supervision
	return v != nil && supervision.SupervisorVerified(v.Supervisor, t.ReviewState(), t.Priority, v.LastReview())
}

// keepOwnerConfirmation preserves the requested human check across Main's
// acceptance of a delegated review and recovery of that acceptance.
func (s *Service) keepOwnerConfirmation(t Todo) bool {
	v := t.Supervision
	return v != nil && len(v.Reviews) > 1 && v.Reviews[len(v.Reviews)-2].Verdict == sigMainCloseout && s.ownerVerifies(t)
}

// verifyBySupervisor passes task id's "Please verify" for its supervisor, as the owner's "Pass" would (the task is
// verified, its cards say who passed it), and so a done or cannot conclusion its owner was to acknowledge; false when
// there is none waiting (a decision, a claim still going out, one passed already or from before the latest reopen) or
// a high-priority auto-judged task without supervisor verification.
// errAcceptStore: the asks could not be read or saved.
func (s *Service) verifyBySupervisor(ctx context.Context, id string) (bool, error) {
	t, todoOK := s.todoNow(id)
	if todoOK && s.keepOwnerConfirmation(t) {
		return false, nil
	}
	b := &s.accept
	b.mu.Lock()
	a, err := s.readAcceptLocked(ctx, id)
	if err != nil {
		b.mu.Unlock()
		return false, errAcceptStore
	}
	if a == nil || decideAsk(a) || a.AskedAt.IsZero() || !a.AcceptedAt.IsZero() || todoOK && acceptAskStale(a, t) ||
		!a.Conclusion && t.Priority == "high" && !supervisorVerified(t) {
		b.mu.Unlock()
		return false, nil
	}
	a.AcceptedAt, a.BySupervisor = time.Now().UTC(), true
	if err := s.saveAcceptErrLocked(ctx, id, a); err != nil {
		a.AcceptedAt, a.BySupervisor = time.Time{}, false
		b.mu.Unlock()
		return false, fmt.Errorf("%w: %w", errAcceptStore, err)
	}
	cp := *a
	b.mu.Unlock()
	s.askChanged(ctx)
	if !cp.Conclusion {
		s.taskVerified(ctx, id, cp)
	}
	return true, nil
}

// verifySupervisedAsks passes every "Please verify" or done conclusion still waiting whose task its supervisor accepted
// (supervisorVerified).
func (s *Service) verifySupervisedAsks(ctx context.Context) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		s.logf("acceptance: supervisor verify: %v", err)
		return
	}
	b := &s.accept
	b.mu.Lock()
	asks, err := s.activeAcceptLocked(ctx)
	if err != nil {
		b.mu.Unlock()
		return
	}
	ids := make(map[string]struct{})
	for id, a := range asks {
		if !decideAsk(a) && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() {
			ids[id] = struct{}{}
		}
	}
	b.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		s.verifySupervisedAsk(ctx, id)
	}
}

func (s *Service) verifySupervisedAsk(ctx context.Context, id string) {
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	t, ok := s.todoNow(id)
	if !ok {
		return
	}
	if !supervisorVerified(t) {
		return
	}
	if ok, err := s.verifyBySupervisor(ctx, id); err != nil {
		s.logf("task %s: supervisor verify: %v", id, err)
	} else if ok {
		s.logf("task %s: its \"Please verify\" passed by its supervisor's acceptance", id)
	}
}

// withdrawVerify retires the unanswered "Please verify" an older build left with to-do id's owner: its supervisor looks
// at the work again instead (settleLegacyReviews).
func (s *Service) withdrawVerify(ctx context.Context, id string) error {
	b := &s.accept
	b.mu.Lock()
	defer b.mu.Unlock()
	a, err := s.readAcceptLocked(ctx, id)
	if err != nil {
		return errAcceptStore
	}
	if a == nil || decideAsk(a) || a.Conclusion || a.AskedAt.IsZero() || !a.AcceptedAt.IsZero() {
		return nil
	}
	a.AcceptedAt, a.Superseded = time.Now().UTC(), true
	if err := s.saveAcceptErrLocked(ctx, id, a); err != nil {
		a.AcceptedAt, a.Superseded = time.Time{}, false
		return fmt.Errorf("%w: %w", errAcceptStore, err)
	}
	return nil
}
