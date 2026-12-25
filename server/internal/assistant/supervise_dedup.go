package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

const superviseDedupKey = "assistant.supervision_dedup"

type superviseFingerprint = supervision.Fingerprint

func (s *Service) newSupervisionDomain() *supervision.Domain {
	return supervision.New(supervision.Dependencies{Now: time.Now, Pause: time.Sleep, Logf: func(format string, args ...any) { s.logf(format, args...) }, Issues: supervisionIssues{s},
		Reports: supervisionLeaderReports{s}, Ledger: supervisionDigestLedger{s}, Cancellation: supervisionCancellation{s}})
}

type supervisionDigestLedger struct{ s *Service }

func (h supervisionDigestLedger) ReadFingerprints(ctx context.Context, out *map[string]supervision.Fingerprint) (bool, error) {
	if st := h.s.store(); st != nil {
		_, err := st.Setting(ctx, superviseDedupKey, out)
		return true, err
	}
	return false, nil
}

func (h supervisionDigestLedger) SaveFingerprints(ctx context.Context, fingerprints map[string]supervision.Fingerprint) error {
	if st := h.s.store(); st != nil {
		return st.PutSetting(ctx, superviseDedupKey, fingerprints)
	}
	return nil
}

func (h supervisionDigestLedger) PendingDeliveries(ctx context.Context) (map[string]supervision.PendingDelivery, error) {
	r := &h.s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	if !h.s.relayLocked(ctx) {
		return nil, errors.New("load supervision outbox")
	}
	pending := make(map[string]supervision.PendingDelivery, len(r.st.SupervisePending))
	for id, g := range r.st.SupervisePending {
		pending[id] = supervision.PendingDelivery{Key: g.Key, Predecessors: g.PendingPredecessors}
	}
	return pending, nil
}

func (h supervisionDigestLedger) TodoClosedAt(id string) (*time.Time, bool, bool) {
	return h.s.todoClosedAt(id)
}

func (h supervisionDigestLedger) Assigned(id string) bool {
	t, ok := h.s.todoNow(id)
	return ok && t.Supervision.Assigned()
}

func deliverySignals(signals []superviseSignal) []supervision.DeliverySignal {
	out := make([]supervision.DeliverySignal, len(signals))
	for i := range signals {
		out[i] = supervision.DeliverySignal{ID: signals[i].id(), Signal: (*supervision.Signal)(&signals[i])}
	}
	return out
}

func (s *Service) reserveSupervision(ctx context.Context, entries []prompts.SuperviseEntry, signals []superviseSignal, now time.Time) ([]prompts.SuperviseEntry, []superviseSignal, func(), error) {
	return s.reserveSupervisionDelivery(ctx, entries, signals, now, supervision.ConversationDelivery)
}

func (s *Service) reserveSupervisionDelivery(ctx context.Context, entries []prompts.SuperviseEntry, signals []superviseSignal, now time.Time, delivery supervision.DigestDelivery) ([]prompts.SuperviseEntry, []superviseSignal, func(), error) {
	return supervision.ReserveDigestEntries(ctx, s.supervisionFlow, entries, signals, deliverySignals(signals), now, delivery)
}

func (s *Service) forgetSupervision(ctx context.Context, signals []superviseSignal, _ string) error {
	return s.supervisionFlow.ReleaseDigest(ctx, deliverySignals(signals))
}

// wakeBooks remember, by signal kind, the wakes a sweep raises and that were told already.
func (s *Service) wakeBooks() map[string]*supervision.WakeBook {
	b := &s.supervise
	b.wakesOnce.Do(func() {
		book := func(setting string) *supervision.WakeBook {
			return &supervision.WakeBook{Setting: setting, Now: s.closeoutNow, Logf: s.logf, Store: func() supervision.WakeStore {
				if st := s.store(); st != nil {
					return st
				}
				return nil
			}}
		}
		b.wakes = map[string]*supervision.WakeBook{
			sigTodoReady: book("assistant.todo_ready_wakes"), sigParentCloseout: book("assistant.parent_closeout_wakes"),
		}
	})
	return b.wakes
}

// wakesTold marks the wakes among the delivered or durably queued signals told, so no sweep raises them again.
func (s *Service) wakesTold(ctx context.Context, told []superviseSignal) {
	for _, g := range told {
		if book := s.wakeBooks()[g.Kind]; book != nil && g.Todo != "" && g.Key != "" {
			book.Told(ctx, supervision.Signal(g))
		}
	}
}

// resetWakes forgets the wakes to-do id had before it was reopened: queued, told and deduplicated.
func (s *Service) resetWakes(ctx context.Context, id string) {
	for kind, book := range s.wakeBooks() {
		s.supervise.mu.Lock()
		s.supervise.ClearTaskSignalLocked(superviseSignal{Todo: id, Kind: kind}.id())
		s.supervise.mu.Unlock()
		book.Forget(ctx, func(marked string) bool { return marked == id })
		s.supervise.dedupMu.Lock()
		s.supervisionFlow.ResetTaskDigest(ctx, id, kind)
		s.supervise.dedupMu.Unlock()
	}
}

// pruneWakes drops the marks of closed and deleted to-dos.
func (s *Service) pruneWakes(ctx context.Context) {
	for _, book := range s.wakeBooks() {
		book.Forget(ctx, func(id string) bool { t, ok := s.todoNow(id); return !ok || t.DoneAt != nil })
	}
}

func (s *Service) restoreDigest(signals []superviseSignal) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	b.RestoreDigestLocked(signals, s.updateSupervisePending)
	s.retryDigestLocked(s.superviseTimings().urgent)
}
