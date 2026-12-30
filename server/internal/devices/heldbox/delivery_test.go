package heldbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type queuedReceiptStore struct {
	repairStore
	queued Operation
	writes int
}

func (s *queuedReceiptStore) DiscardHeldTry(_ context.Context, seq int64, attempts int) (bool, error) {
	if seq != s.queued.Seq || attempts != s.queued.Attempts {
		return false, nil
	}
	s.writes++
	if s.writes == 1 {
		return false, errors.New("receipt write failed")
	}
	s.queued = Operation{}
	return true, nil
}

func TestQueuedReceiptRepairCannotConfirmDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	op := Operation{Seq: 3, Attempts: 2, OpID: proto.A2ADeliveryPrefix + "reply", MachineID: "box", SessionID: "agent", State: stateSending}
	next := Operation{Seq: 4, OpID: "next", MachineID: op.MachineID, SessionID: op.SessionID, State: stateWaiting, Interaction: true, Call: json.RawMessage(`"next"`)}
	// Lookup also fails while the store is down. A known node handoff needs no lookup.
	st := &queuedReceiptStore{repairStore: repairStore{operation: next}, queued: op}
	machine := &testMachine{listed: time.Unix(1, 0)}
	var sends int
	h := New(Dependencies{
		Store: st, Clock: testClock{}, Changed: func(string) {}, Logf: func(string, ...any) {},
		Machine: func(string) Machine { return machine }, Dispatch: func(run func()) { run() },
		Deliver: func(_ context.Context, raw json.RawMessage, _ string, _ bool) (Outcome, string) {
			sends++
			if string(raw) != string(next.Call) {
				t.Fatalf("replayed the queued input: %s", raw)
			}
			return Delivered, ""
		},
	})
	h.ctx = ctx
	if !h.Load(ctx) {
		t.Fatal("load failed")
	}
	h.rows[op.MachineID] = []*heldRow{newHeldRow(op), newHeldRow(next)}
	if !h.heldSettle(ctx, op.MachineID, op.SessionID, op.Seq, Queued, "", false) || len(h.gone) != 1 {
		t.Fatal("failed receipt write did not leave the queue free and the receipt pending")
	}
	h.WakeAll()
	h.Repair(ctx)
	h.Repair(ctx)
	h.WakeAll()
	if sends != 1 || st.writes != 2 || st.queued.Seq != 0 || st.operation.Seq != 0 || len(h.gone) != 0 {
		t.Fatalf("sends=%d unconfirmed writes=%d queue=%d next=%d repairs=%v", sends, st.writes, st.queued.Seq, st.operation.Seq, h.gone)
	}
}
