package assistant

import (
	"context"
	"fmt"
	"slices"
	"time"
)

type acceptResult struct {
	taken bool
}

func acceptSucceeded() acceptResult { return acceptResult{taken: true} }

// acceptTryAsDismissalLocked holds only this task's action lock across its send, not the book mutex.
func (s *Service) acceptTryAsDismissalLocked(ctx context.Context, id, card string, askedAt time.Time) (acceptResult, error) {
	t, todoOK := s.todoNow(id)
	b := &s.accept
	b.mu.Lock()
	a, err := s.readAcceptLocked(ctx, id)
	if err != nil {
		b.mu.Unlock()
		return acceptResult{}, errAcceptStore
	}
	if a == nil || a.AskedAt.IsZero() || !askedAt.IsZero() && !a.AskedAt.Equal(askedAt) ||
		!a.AcceptedAt.IsZero() || (todoOK && acceptAskStale(a, t)) || (card != "" && card != a.MessageID && !slices.Contains(a.Messages, card)) ||
		retiredDecision(a) {
		b.mu.Unlock()
		return acceptResult{}, nil
	}
	if a.OutsideID != "" {
		asked := a.AskedAt.UTC().Format(timeKeyLayout)
		recommend := a.Recommend
		b.mu.Unlock()
		if recommend == "" {
			return acceptResult{}, nil
		}
		return s.answerOutside(ctx, id, asked, outsideAnswer{Option: recommend}, false)
	}
	a.AcceptedAt = time.Now().UTC()
	if err := s.saveAcceptErrLocked(ctx, id, a); err != nil {
		a.AcceptedAt = time.Time{}
		b.mu.Unlock()
		s.logf("task %s: acceptance: save: %v", id, err)
		return acceptResult{}, fmt.Errorf("%w: %w", errAcceptStore, err)
	}
	cp := *a
	b.mu.Unlock()
	s.askChanged(ctx)
	if !cp.Conclusion {
		s.taskVerified(ctx, id, cp)
	}
	return acceptSucceeded(), nil
}

// taskVerified marks deployed task id verified when its "Please verify" ask passes.
func (s *Service) taskVerified(ctx context.Context, id string, _ acceptAsk) {
	s.setTaskStageKind(ctx, id, "verify", "", "", true)
}
