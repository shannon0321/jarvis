package assistant

import (
	"context"
	"errors"
	"sync"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// preparedApproval is the process-local continuation behind one permission card.
// Its fields are guarded by Service.fleet.mu except op and caller, which are immutable.
type preparedApproval struct {
	connection   bool
	op           approvalops.Operation
	caller       context.Context
	outcome      approvalops.Outcome
	result       proto.Resolution
	err          error
	finished     bool
	reportStatus string

	clarified bool
	waiting   bool // its decision window ended unanswered and it was kept for the owner (keepWaiting)
	release   chan struct{}
	attempt   *waitAttempt
	terminal  bool

	decisionTimer    *time.Timer
	decisionDeadline time.Time
}

type waitAttempt struct {
	done chan struct{}
}

var (
	errApprovalClarifying = errors.New("approval is waiting")
	errClarifyUnavailable = errors.New("this approval cannot be prepared")
	// approvalInitialWait bounds how long a prepared tool call holds its conversation's turn before returning the
	// non-final waiting result. The owner still has the much longer waiting window to answer the retained card.
	approvalInitialWait = 75 * time.Second
	// approvalWaitingWindow is how long a prepared card stays pending after the original tool call returned unanswered.
	approvalWaitingWindow = 24 * time.Hour
)

// waitPreparedCard registers an authoritative prepared approval. The original caller returns either its final tool
// result or, if its initial wait expires unanswered, a non-final Waiting outcome while the card stays pending.
func (s *Service) waitPreparedCard(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
	if reservedCard(ix) && !(op.NativeOnly && ix.ToolName == approvalops.LauncherTool) || ix.Kind != proto.IxPermission || op.Apply == nil {
		return approvalops.Outcome{}, errClarifyUnavailable
	}
	if !op.NativeOnly {
		if r, ok := s.bypassAutoAllow(ctx, ix); ok {
			return finishOneShot(ctx, r, op)
		}
	}
	if approvalops.Settings(ctx) == approvalops.OwnerOnly { // the taint fence left its approval to this card (asksOwnerItself)
		ix, op = s.untrustedCard(ctx, ix, op)
	}
	live := ix.MachineID != "" && ix.SessionID != ""
	if live {
		if err := s.conversationAvailable(ctx, ix.MachineID, ix.SessionID); err == nil {
			s.fleet.mu.Lock()
			_, listed := s.fleet.prev[ix.MachineID][ix.SessionID]
			s.fleet.mu.Unlock()
			if !listed {
				if _, ok := s.session(ctx, ix.MachineID, ix.SessionID); !ok {
					live = false
				}
			}
		}
	}
	if !live && op.NativeOnly {
		return approvalops.Outcome{}, errClarifyUnavailable
	}
	if !live {
		return s.waitOneShotPreparedCard(ctx, ix, op)
	}
	state := &preparedApproval{op: op, caller: ctx, release: make(chan struct{}), decisionDeadline: ix.ExpiresAt}
	_, err := s.waitInteractionPrepared(ctx, s.ownCard(ctx, ix), state)
	if errors.Is(err, errApprovalClarifying) {
		return approvalops.Outcome{Clarifying: true, Text: approvalops.WaitingText}, nil
	}
	if err != nil {
		return approvalops.Outcome{}, err
	}
	if state.err != nil {
		return approvalops.Outcome{}, state.err
	}
	return state.outcome, nil
}

// untrustedCard is a settings card that stands for the taint fence's own: it says that the turn took in untrusted
// input, and like the fence's card it is private, the owner's alone and answered with the fence's refusals.
func (s *Service) untrustedCard(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (proto.Interaction, approvalops.Operation) {
	ix.Summary = i18n.T(s.lang(ctx), "assistant-causality.untrusted") + "\n\n" + ix.Summary
	ix.Private, ix.HookRoute = true, string(hookwire.AskOwner)
	args := i18n.Args{"tool": "persona_settings"}
	op.NativeOnly = true
	op.Denied = i18n.T(i18n.En, "assistant-causality.owner_denied", args)
	op.Unanswered = i18n.T(i18n.En, "assistant-causality.owner_timeout", args)
	return ix, op
}

// awaitPrepared releases only the original tool call when it moves to the waiting window. Final resolution, expiry and
// replacement still finish the interaction normally.
func (s *Service) awaitPrepared(ctx context.Context, p *pending, auxiliary bool) (proto.Resolution, error) {
	s.fleet.mu.Lock()
	if p.resolved == nil {
		p.resolved = make(chan struct{})
	}
	resolved := p.resolved
	s.fleet.mu.Unlock()
	terminal := func() (proto.Resolution, error) {
		s.fleet.mu.Lock()
		r := p.prepared.result
		s.fleet.mu.Unlock()
		s.finishInteraction(p.ix.ID)
		return r, nil
	}
	select {
	case <-resolved:
		return terminal()
	default:
	}
	select {
	case <-resolved:
		return terminal()
	case <-p.prepared.release:
		select {
		case <-resolved:
			return terminal()
		default:
		}
		return proto.Resolution{}, errApprovalClarifying
	case <-ctx.Done():
		s.fleet.mu.Lock()
		settled := p.claimed || p.prepared.terminal
		orphaned := false
		if !settled && !auxiliary && p.ix.Resumable && s.fleet.interactions[p.ix.ID] == p {
			orphaned = s.orphanLocked(p)
		}
		s.fleet.mu.Unlock()
		if settled {
			<-resolved
			return terminal()
		}
		if auxiliary {
			return proto.Resolution{Dismiss: true}, nil
		}
		if orphaned {
			return proto.Resolution{Dismiss: true}, nil
		}
		s.endPrepared(p, "cancelled", "The approval was cancelled before the owner answered; nothing changed.")
		return proto.Resolution{}, ctx.Err()
	}
}

// startPreparedTimer is called after the card is registered and announced.
func (s *Service) startPreparedTimer(p *pending) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if p.prepared == nil || p.prepared.terminal {
		return
	}
	wait := min(max(0, time.Until(p.ix.ExpiresAt)), approvalInitialWait)
	if p.prepared.connection {
		p.prepared.decisionTimer = time.AfterFunc(time.Until(p.ix.ExpiresAt), func() { s.endPrepared(p, "expired", "") })
		return
	}
	p.prepared.decisionTimer = time.AfterFunc(wait, func() {
		s.expirePrepared(p)
	})
}

func (s *Service) expirePrepared(p *pending) {
	s.fleet.mu.Lock()
	orphaned := false
	if a := p.prepared; p.ix.Resumable && a != nil && !a.clarified && !p.claimed &&
		s.fleet.interactions[p.ix.ID] == p && a.caller.Err() != nil {
		orphaned = s.orphanLocked(p)
	}
	s.fleet.mu.Unlock()
	if orphaned {
		return
	}
	if s.keepWaiting(p) {
		return
	}
	s.endPreparedIf(p, "expired", "", nil)
}

// keepWaiting is the end of an unanswered card's first decision window. Its original tool call returns a non-final
// result (approvalops.WaitingText), the card stays pending for approvalWaitingWindow more with its new deadline told
// to the apps, and its final outcome reaches the conversation through the approval journal.
func (s *Service) keepWaiting(p *pending) bool {
	for {
		s.fleet.mu.Lock()
		a := p.prepared
		if a == nil || a.terminal || p.claimed || s.fleet.interactions[p.ix.ID] != p || a.clarified ||
			a.caller.Err() != nil {
			s.fleet.mu.Unlock()
			return false
		}
		if attempt := a.attempt; attempt != nil {
			s.fleet.mu.Unlock()
			<-attempt.done
			continue
		}
		attempt := &waitAttempt{done: make(chan struct{})}
		a.attempt = attempt
		ix := p.ix
		s.fleet.mu.Unlock()

		err := s.approvalJournalStarted(context.Background(), ix)
		s.fleet.mu.Lock()
		a.attempt = nil
		close(attempt.done)
		ended := a.terminal || p.claimed || s.fleet.interactions[p.ix.ID] != p
		if err != nil || ended || a.caller.Err() != nil {
			s.fleet.mu.Unlock()
			if err != nil {
				s.logf("approval %s: could not keep the unanswered card waiting, it expires: %v", ix.ID, err)
				return false
			}
			s.approvalJournalAborted(context.Background(), ix.ID)
			return ended
		}
		a.clarified, a.waiting = true, true
		p.ix.ExpiresAt = time.Now().Add(approvalWaitingWindow).UTC()
		a.decisionDeadline = p.ix.ExpiresAt
		ix = p.ix
		if a.decisionTimer != nil {
			a.decisionTimer.Stop()
		}
		a.decisionTimer = time.AfterFunc(approvalWaitingWindow, func() { s.expirePrepared(p) })
		s.fleet.mu.Unlock()
		s.show(ix)
		close(a.release)
		return true
	}
}

// approvalBook is defined here; its durable journal implementation is in approval_journal.go.
type approvalBook struct {
	mu         sync.Mutex
	loaded     bool
	list       []approvalJournalEntry
	delivering bool
	again      bool
	retry      bool
}

// presentConnection releases the tool immediately. Only a native answer can resume the retained operation.
func (s *Service) presentConnection(ctx context.Context, ix proto.Interaction, op approvalops.Operation) error {
	if ix.Connection == nil || ix.ToolName != proto.ConnectionTool || ix.Kind != proto.IxPermission || ix.SessionID == "" || ix.MachineID == "" || op.Apply == nil {
		return errClarifyUnavailable
	}
	if err := s.conversationAvailable(ctx, ix.MachineID, ix.SessionID); err != nil {
		return err
	}
	_, err := s.waitInteractionPrepared(ctx, ix, &preparedApproval{connection: true, op: op, caller: context.WithoutCancel(ctx), decisionDeadline: ix.ExpiresAt})
	return err
}
