package heldbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type testClock struct{}

func (testClock) Now() time.Time { return time.Now() }

type testMachine struct {
	Machine
	listed time.Time
}

func (m *testMachine) Availability(string) (time.Time, bool) {
	return m.listed, !m.listed.IsZero()
}
func (*testMachine) InteractionPending(string) bool { return false }
func (*testMachine) SessionWorking(string) bool     { return false }
func (*testMachine) SessionsRevision() uint64       { return 0 }

type repairStore struct {
	Store
	operation Operation
	lost      bool
	deleting  chan struct{}
	deleted   chan struct{}
	claims    int
}

func (s *repairStore) Recover(context.Context) (int64, error)    { return 0, nil }
func (s *repairStore) List(context.Context) ([]Operation, error) { return nil, nil }

func (s *repairStore) Put(_ context.Context, op Operation) (Operation, bool, error) {
	if s.operation.Seq != 0 {
		return s.operation, false, nil
	}
	op.Seq, op.State = 1, stateWaiting
	s.operation = op
	if s.lost {
		return Operation{}, false, errors.New("write acknowledgement lost")
	}
	return op, true, nil
}

func (s *repairStore) Lookup(context.Context, string, string, string) (Operation, bool, error) {
	return Operation{}, false, errors.New("store unavailable")
}

func (s *repairStore) DeleteUnsure(context.Context, string, string, string) (bool, error) {
	close(s.deleting)
	<-s.deleted
	s.operation = Operation{}
	return true, nil
}

func (s *repairStore) Claim(_ context.Context, seq int64, now time.Time) (Operation, bool, error) {
	if s.operation.Seq != seq || s.operation.State != stateWaiting {
		return Operation{}, false, nil
	}
	s.claims++
	s.operation.Attempts++
	s.operation.State, s.operation.TriedAt = stateSending, now
	return s.operation, true, nil
}

func (s *repairStore) DeleteHeldTry(_ context.Context, seq int64, attempts int) (bool, error) {
	if s.operation.Seq != seq || s.operation.State != stateSending || s.operation.Attempts != attempts {
		return false, nil
	}
	s.operation = Operation{}
	return true, nil
}

func TestHeldUnsureRepairWaitsForARehold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &repairStore{lost: true, deleting: make(chan struct{}), deleted: make(chan struct{})}
		machine := &testMachine{}
		var sent []string
		h := New(Dependencies{
			Store: st, Clock: testClock{}, Machine: func(string) Machine { return machine },
			Changed: func(string) {}, Logf: func(string, ...any) {}, Dispatch: func(run func()) { run() },
			Deliver: func(_ context.Context, raw json.RawMessage, _ string, _ bool) (Outcome, string) {
				sent = append(sent, string(raw))
				return Delivered, ""
			},
		})
		ctx := t.Context()
		h.ctx = ctx
		hold := func(payload string) (*proto.UndeliveredMessage, error) {
			return h.Hold(ctx, "box", "session", "input", i18n.En, func() string { return "Computer" },
				func() ([]byte, error) { return []byte(payload), nil })
		}
		if msg, err := hold("original"); msg != nil || err != nil {
			t.Fatalf("hold with lost acknowledgement: %+v, %v", msg, err)
		}
		st.lost = false
		go h.Repair(ctx)
		<-st.deleting
		type result struct {
			msg *proto.UndeliveredMessage
			err error
		}
		held := make(chan result, 1)
		go func() {
			msg, err := hold("replacement")
			held <- result{msg, err}
		}()
		synctest.Wait()
		if len(held) != 0 || string(st.operation.Call) != "original" {
			t.Error("re-hold completed before the unsure row was deleted")
		}
		close(st.deleted)
		if r := <-held; r.msg == nil || r.msg.ID != "input" || r.err != nil {
			t.Fatalf("re-hold: %+v, %v", r.msg, r.err)
		}
		synctest.Wait()
		if row := h.rows["box"][0]; row.Call != nil {
			t.Fatal("the in-memory queue kept the call payload")
		}
		machine.listed = time.Now()
		h.WakeAll()
		h.WakeAll()
		if len(sent) != 1 || sent[0] != "replacement" || st.claims != 1 || st.operation.Seq != 0 {
			t.Fatalf("sent %q, claims %d, remaining sequence %d", sent, st.claims, st.operation.Seq)
		}
	})
}

type loadStore struct {
	Store
	started chan struct{}
	finish  chan struct{}
	calls   int
}

func (s *loadStore) Recover(context.Context) (int64, error) {
	s.calls++
	close(s.started)
	<-s.finish
	return 0, nil
}

func (*loadStore) List(context.Context) ([]Operation, error) { return nil, nil }

func TestHeldLoadCoalescesWithoutBlockingOutboxReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &loadStore{started: make(chan struct{}), finish: make(chan struct{})}
		h := New(Dependencies{Store: st, Clock: testClock{}})
		loaded := make(chan bool, 2)
		go func() { loaded <- h.Load(t.Context()) }()
		<-st.started
		go func() { loaded <- h.Load(t.Context()) }()
		if _, _, ready := h.Outbox(OutboxQuery{}, "", i18n.En); ready {
			t.Error("outbox became ready before recovery completed")
		}
		synctest.Wait()
		close(st.finish)
		if first, second := <-loaded, <-loaded; !first || !second || st.calls != 1 {
			t.Fatalf("load results %t, %t, store calls %d", first, second, st.calls)
		}
	})
}
