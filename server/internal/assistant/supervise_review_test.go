package assistant

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
)

func TestReviewRetiresOnlyAppliedOccurrences(t *testing.T) {
	fx := newAttachedSupervisorFixtureOn(t, todoTestDB(t))
	s, v := fx.s, fx.todo.Supervision
	freezeDigestTimers(t.Context(), s)
	old := superviseSignal{Todo: fx.todo.ID, Kind: sigWorkerStopped, Key: "first", Machine: "box", Session: fx.worker.SessionID}
	newer := old
	newer.Key = "second"
	check := superviseSignal{Todo: fx.todo.ID, Kind: sigCheckDue, Key: "check"}
	fault := superviseSignal{Todo: fx.todo.ID, Kind: sigWorkerFault, Key: "fault"}
	receipts := []supervision.DeliveryReceipt{
		supervision.Receipt(old.SignalValue(), v.Supervisor, v.Revision),
		supervision.Receipt(check.SignalValue(), v.Supervisor, v.Revision),
		supervision.Receipt(fault.SignalValue(), v.Supervisor, v.Revision+1),
	}
	key := s.sessionKey("box", fx.lead.SessionID)
	batch := map[string][]supervision.DeliveryReceipt{old.Todo: receipts}
	finish := s.supervise.runs.OfferDelivery(key, supervision.Targets{old.Todo: {sigWorkerStopped, sigCheckDue, sigWorkerFault}}, batch)
	s.supervise.runs.NativeApplied(key, supervision.DeliveryID(supervision.WithDelivery(t.Context(), batch)))
	finish(false)
	for _, g := range []superviseSignal{old, check, fault, newer} {
		s.signal(g)
	}
	fx.parkFor(t, "8m", "Wait for the external check")
	verify := func(where string, pending map[string]superviseSignal) {
		t.Helper()
		if _, exists := pending[check.id()]; exists || pending[newer.id()].Key != newer.Key || pending[fault.id()].Key != fault.Key {
			t.Errorf("%s pending after review: %+v", where, pending)
		}
	}
	s.supervise.mu.Lock()
	verify("memory", s.supervise.Pending)
	s.supervise.mu.Unlock()
	verify("durable", storedSupervisePending(t, s))
}
