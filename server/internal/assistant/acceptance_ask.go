package assistant

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// askAcceptance keeps task t's "Please verify" ask once (reply: what its agent said last, on machine/session).
// The ask is kept card-less (NoCard), and the briefing and the snapshot list it.
func (s *Service) askAcceptance(t Todo, machine, session, reply string) {
	s.askAcceptanceRound(t, machine, session, reply, false)
}

// askAcceptanceRound is askAcceptance; again: the owner is to look after all (task_review user_check), so an ask of this
// round already passed (by the assistant or the supervisor) gives way to a new one.
func (s *Service) askAcceptanceRound(t Todo, machine, session, reply string, again bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b := &s.accept
	b.mu.Lock()
	old, err := s.readAcceptLocked(ctx, t.ID)
	if err != nil {
		b.mu.Unlock()
		return
	}
	var earlier []string
	if old != nil && (old.AskedAt.IsZero() || !old.Conclusion) && !acceptAskStale(old, t) &&
		!(again && !old.AskedAt.IsZero() && !old.AcceptedAt.IsZero()) {
		b.mu.Unlock()
		return
	} else if old != nil && outsideDecisionOpen(old, t) {
		b.mu.Unlock()
		return
	} else if old != nil {
		earlier = lastOf(slices.Concat(old.Earlier, old.Messages), acceptEarlierMost)
	}
	b.asks[t.ID] = &acceptAsk{Earlier: earlier}
	b.mu.Unlock()
	a := s.acceptLines(ctx, t, machine, session, reply)
	a.MachineID, a.SessionID, a.AskedAt, a.Earlier = machine, session, time.Now().UTC(), earlier
	if !s.ownerVerifies(t) {
		s.assistantAccepts(ctx, t, a)
		return
	}
	s.postAsk(ctx, t, a)
}

func (s *Service) ownerVerifies(t Todo) bool {
	return t.Priority == "high" || s.ownerVerifiesAll
}

func (s *Service) assistantAccepts(ctx context.Context, t Todo, a acceptAsk) {
	a.NoCard, a.ByAssistant = true, true
	b := &s.accept
	b.mu.Lock()
	c, err := s.readAcceptLocked(ctx, t.ID)
	if err != nil {
		b.mu.Unlock()
		return
	}
	if c != nil && c.AskedAt.IsZero() {
		a.Earlier = c.Earlier
	} else if c != nil && outsideDecisionOpen(c, t) {
		b.mu.Unlock()
		return
	}
	a.AcceptedAt = time.Now().UTC()
	if err := s.saveAcceptErrLocked(ctx, t.ID, &a); err != nil {
		delete(b.asks, t.ID)
		b.mu.Unlock()
		s.logf("task %s: accepted by the assistant: %v", t.ID, err)
		s.askChanged(ctx)
		return
	}
	cp := a
	b.mu.Unlock()
	s.askChanged(ctx)
	s.taskVerified(ctx, t.ID, cp)
	s.logf("task %s: deployed, accepted by the supervising assistant (not a big feature: the owner is not asked)", t.ID)
}

// postAsk stores ask a in place of task t's claim in the acceptance book (card-less: built-in chat cards are retired).
// posted is always false (no external chat card); presented is true when a conclusion is persisted directly to the Web UI.
func (s *Service) postAsk(ctx context.Context, t Todo, a acceptAsk) (posted, presented bool) {
	a.NoCard = true
	b := &s.accept
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	b.mu.Lock()
	c, err := s.readAcceptLocked(sctx, t.ID)
	if err != nil {
		b.mu.Unlock()
		return false, false
	}
	if c != nil && c.AskedAt.IsZero() {
		a.Earlier = c.Earlier
	} else if c != nil && !a.Conclusion && outsideDecisionOpen(c, t) {
		b.mu.Unlock()
		return false, false
	}
	saveErr := s.saveAcceptErrLocked(sctx, t.ID, &a)
	if saveErr != nil {
		delete(b.asks, t.ID)
		s.logf("acceptance: save: %v", saveErr)
	}
	b.mu.Unlock()
	s.askChanged(ctx)
	return false, a.Conclusion && saveErr == nil
}

// acceptLines builds the verification lines deterministically from the task title, the first link found
// in the reply (falling back to the task page), and the default check prompt — zero model calls.
func (s *Service) acceptLines(ctx context.Context, t Todo, machine, session, reply string) acceptAsk {
	l := s.botLang(ctx)
	web := s.webBase(ctx)
	link := ""
	firstURL := ""
	for _, u := range urlRe.FindAllString(reply, -1) {
		cleaned := strings.TrimRight(u, ".,;:!?")
		if cleaned == "" {
			continue
		}
		if firstURL == "" {
			firstURL = cleaned
		}
		if !prLink.MatchString(cleaned) {
			link = cleaned
			break
		}
	}
	if link == "" {
		link = firstURL
	}
	if link == "" {
		link = todoLink(web, t.ID)
	}
	if link == "" && web != "" && session != "" {
		link = sessionLink(web, machine, session, false)
	}
	return acceptAsk{
		Changed: clip(oneLine(t.Title), 40),
		Link:    link,
		How:     i18n.T(l, "assistant-reports.accept_how_default"),
	}
}
