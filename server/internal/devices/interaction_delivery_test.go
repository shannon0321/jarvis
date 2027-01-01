package devices

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDirectOwnerInteractionWaitsForIdleAndKeepsOrder(t *testing.T) {
	for _, code := range []string{proto.CodeInteractionPending, assistantwire.CodeConversationBusy} {
		t.Run(code, func(t *testing.T) {
			testDirectOwnerWaitsForIdle(t, code)
		})
	}
}

func testDirectOwnerWaitsForIdle(t *testing.T, code string) {
	store := newHeldMem()
	d, _ := heldDevices(t, store, time.Hour)
	var attempts atomic.Int32
	node := &heldNode{answer: func(p map[string]any) (any, error) {
		if p["owner_input"] != true {
			t.Error("lost owner provenance")
		}
		if attempts.Add(1) == 1 {
			return nil, &rpc.Error{Code: code, Data: json.RawMessage(`{"delivered":"none"}`)}
		}
		return map[string]any{"ok": true}, nil
	}}
	node.setStatus("s1", proto.StatusWorking)
	up := make(chan struct{})
	m := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "working", func() bool { return m.sessionWorking("s1") })
	for _, id := range []string{"agent-send-owner", "second", "second", "cancel-me"} {
		p := heldSend("mac", "s1", id, "owner input")
		p.InteractionHold, p.Hold = p.Hold, nil
		out, err := d.Call(t.Context(), p)
		msg := heldAnswerOf(t, out, err)
		if msg.ID != id || msg.State != proto.UndeliveredWaiting || msg.Computer == "" || !msg.HeldForInteraction {
			t.Fatalf("held reply: %+v", msg)
		}
	}
	heldIdle(t, d)
	if got := node.sent(); !slices.Equal(got, []string{"agent-send-owner"}) {
		t.Fatalf("premature sends: %v", got)
	}
	if n, err := d.CancelPendingAgentSends(t.Context(), "mac", "s1"); err != nil || n != 0 {
		t.Fatalf("automated cancellation affected owner: %d %v", n, err)
	}
	if ok, err := d.heldDelete(t.Context(), "mac", "s1", "cancel-me"); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	if ids := heldIDs(d.HeldMessages("mac", i18n.En)["s1"]); !slices.Equal(ids, []string{"agent-send-owner", "second"}) {
		t.Fatalf("held order: %v", ids)
	}
	node.setStatus("s1", proto.StatusIdle)
	eventually(t, 5*time.Second, "idle drain", func() bool { return len(store.all()) == 0 })
	heldIdle(t, d)
	if got := node.sent(); !slices.Equal(got, []string{"agent-send-owner", "agent-send-owner", "second"}) {
		t.Fatalf("node attempts: %v", got)
	}
}

func TestDirectOwnerResumesOnInteractionCloseAndStopsOnUnknown(t *testing.T) {
	store := newHeldMem()
	d, _ := heldDevices(t, store, time.Hour)
	var pending atomic.Bool
	pending.Store(true)
	d.opts.InteractionPending = func(string, string) bool { return pending.Load() }
	node := &heldNode{answer: func(map[string]any) (any, error) {
		if pending.Load() {
			return nil, &rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"none"}`)}
		}
		return nil, &rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"unknown"}`)}
	}}
	node.setStatus("s1", proto.StatusWorking)
	up := make(chan struct{})
	m := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "working", func() bool { return m.sessionWorking("s1") })
	p := heldSend("mac", "s1", "owner", "follow up")
	p.InteractionHold, p.Hold = p.Hold, nil
	out, err := d.Call(t.Context(), p)
	heldAnswerOf(t, out, err)
	heldIdle(t, d)
	if len(node.sent()) != 1 {
		t.Fatalf("attempts with open card: %v", node.sent())
	}
	pending.Store(false)
	d.heldWake("mac")
	heldIdle(t, d)
	heldTicks(t, d, 2)
	if rows := store.all(); len(rows) != 1 || rows[0].Failure != managerstore.HeldUnclear || len(node.sent()) != 2 {
		t.Fatalf("after interaction closed: attempts=%v, want one uncertain retry", node.sent())
	}
}

func TestInteractionWaitNeverReplaysUnknown(t *testing.T) {
	outcome, _ := heldOutcomeOf(&rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"unknown"}`)})
	if outcome != heldUnclear {
		t.Fatalf("unknown classified as %v, want heldUnclear", outcome)
	}
}

func TestAgentInputWaitsForOwnerQuestionAndDrainsInOrder(t *testing.T) {
	store, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	d, _ := heldDevices(t, store, time.Hour)
	var pending atomic.Bool
	pending.Store(true)
	d.opts.InteractionPending = func(machine, session string) bool {
		return machine == "mac" && session == "s1" && pending.Load()
	}
	const queued, confirmed = proto.A2ADeliveryPrefix + "queued", proto.A2ADeliveryPrefix + "confirmed"
	node := &heldNode{answer: func(p map[string]any) (any, error) {
		return map[string]any{"ok": true, "queued": p["client_msg_id"] == queued}, nil
	}}
	up := make(chan struct{})
	machine := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "session listed", func() bool {
		_, listed := machine.session("s1")
		return listed
	})
	ctx := context.Background()
	body := json.RawMessage(`{"session_id":"s1","client_msg_id":"logical","text":"Wait for the card"}`)
	var pendingErr *rpc.Error
	if _, err := d.CallNode(devicewire.WithLogicalInput(ctx), "mac", "session.send", body); !errors.As(err, &pendingErr) || pendingErr.Code != proto.CodeInteractionPending {
		t.Fatalf("logical dispatch needs a pending refusal, got %v", err)
	}
	want := []string{"agent-send-first", queued, confirmed, "supervisor-third"}
	for _, id := range want {
		params, err := json.Marshal(map[string]string{"session_id": "s1", "client_msg_id": id, "text": "Example input"})
		if err != nil {
			t.Fatal(err)
		}
		method := "session.send"
		if id == "supervisor-third" {
			method = proto.MethodSessionSteer
		}
		out, err := d.CallNode(ctx, "mac", method, params)
		var receipt struct{ Queued bool }
		if err != nil || json.Unmarshal(out, &receipt) != nil || !receipt.Queued {
			t.Fatalf("input %s did not receive a durable queue receipt: %s, %v", id, out, err)
		}
	}
	if got := heldIDs(d.HeldMessages("mac", i18n.En)["s1"]); !slices.Equal(got, want) {
		t.Fatalf("held = %v, want %v", got, want)
	}
	d.heldWake("mac")
	heldIdle(t, d)
	if got := node.sent(); len(got) != 0 || !pending.Load() {
		t.Fatalf("open interaction was bypassed: sends=%v, pending=%v", got, pending.Load())
	}
	answer := json.RawMessage(`{"session_id":"s1","id":"example-question","resolution":{"answers":{"Where?":"Here"}}}`)
	if _, err := d.CallNode(devicewire.WithOwnerAnswer(ctx), "mac", "codex.answer", answer); err != nil {
		t.Fatalf("owner answer could not cross the gate: %v", err)
	}
	pending.Store(false)
	d.heldWake("mac")
	heldIdle(t, d)
	rows, err := store.HeldOperations(ctx, managerstore.HeldKindMessage)
	if got := node.sent(); err != nil || !slices.Equal(got, want) || len(rows) != 0 {
		t.Fatalf("after the answer: sent=%v, held=%d, err=%v", got, len(rows), err)
	}
	if receipt, err := store.HeldDeliveryStatus(ctx, queued); err != nil || receipt.State != managerstore.HeldFailed || receipt.Failure != managerstore.HeldUnconfirmed {
		t.Fatalf("queued: receipt=%+v err=%v", receipt, err)
	}
	if receipt, err := store.HeldDeliveryStatus(ctx, confirmed); err != nil || receipt.State != managerstore.HeldDelivered {
		t.Fatalf("confirmed: receipt=%+v err=%v", receipt, err)
	}
}

// The assistant wakes the held messages when an owner's card ends (assistant.Devices HeldWake): what waited behind the
// card goes then, on every machine, not at the next periodic look.
func TestHeldWakeSendsWhatAnEndedCardHeldWithoutWaitingForTheTick(t *testing.T) {
	store := newHeldMem()
	d, _ := heldDevices(t, store, time.Hour)
	var pending atomic.Bool
	pending.Store(true)
	d.opts.InteractionPending = func(machine, session string) bool {
		return machine == "mac" && session == "s1" && pending.Load()
	}
	node := &heldNode{}
	up := make(chan struct{})
	machine := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "session listed", func() bool {
		_, listed := machine.session("s1")
		return listed
	})
	params, _ := json.Marshal(map[string]string{"session_id": "s1", "client_msg_id": "agent-send-waiting", "text": "Example input"})
	out, err := d.CallNode(context.Background(), "mac", "session.send", params)
	var receipt struct{ Queued bool }
	if err != nil || json.Unmarshal(out, &receipt) != nil || !receipt.Queued {
		t.Fatalf("input behind the card was not held: %s, %v", out, err)
	}
	d.HeldWake()
	heldIdle(t, d)
	if got := node.sent(); len(got) != 0 {
		t.Fatalf("sent while the card was open: %v", got)
	}
	pending.Store(false)
	d.HeldWake()
	heldIdle(t, d)
	if got := node.sent(); !slices.Equal(got, []string{"agent-send-waiting"}) || len(store.all()) != 0 {
		t.Fatalf("after the card ended: sent=%v, held=%v", got, heldIDs(d.HeldMessages("mac", i18n.En)["s1"]))
	}
}

func TestSupervisionAssistantSendRefusesPendingInsteadOfHolding(t *testing.T) {
	store := newHeldMem()
	d, _ := heldDevices(t, store, time.Hour)
	d.opts.InteractionPending = func(machine, session string) bool {
		return machine == "mac" && session == "s1"
	}
	node := &heldNode{}
	up := make(chan struct{})
	machine := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "session listed", func() bool {
		_, listed := machine.session("s1")
		return listed
	})

	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{
			name: "supervision digest with once_id",
			params: map[string]any{
				"session_id":     "s1",
				"once_id":        "sup-digest-1",
				"text":           "Supervision digest",
				"message_source": proto.MessageSource{Kind: proto.SourceSupervision},
			},
		},
		{
			name: "supervision digest without once_id",
			params: map[string]any{
				"session_id":     "s1",
				"text":           "Supervision digest",
				"message_source": proto.MessageSource{Kind: proto.SourceSupervision},
			},
		},
		{
			name: "relayed assistant notice with once_id",
			params: map[string]any{
				"session_id": "s1",
				"once_id":    "relay-notice-1",
				"text":       "Relayed notice",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.params)
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.CallNode(ctx, "mac", assistantwire.DeviceAssistantSend, raw)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != proto.CodeInteractionPending {
				t.Fatalf("CallNode err = %v, want rpc.Error(%s)", err, proto.CodeInteractionPending)
			}
			if got := store.all(); len(got) != 0 {
				t.Fatalf("relayed assistant.send was stashed into held_operations: %+v", got)
			}
		})
	}
	if got := node.sent(); len(got) != 0 {
		t.Fatalf("open interaction was bypassed: sends=%v", got)
	}

	// A non-relayed assistant.send (for example a scheduled trigger without once_id) still holds cleanly.
	raw, _ := json.Marshal(map[string]any{"session_id": "s1", "client_msg_id": "sched-1", "text": "Scheduled trigger"})
	out, err := d.CallNode(ctx, "mac", assistantwire.DeviceAssistantSend, raw)
	var receipt struct{ Queued bool }
	if err != nil || json.Unmarshal(out, &receipt) != nil || !receipt.Queued {
		t.Fatalf("non-relayed assistant.send did not hold: %s, %v", out, err)
	}
	if got := heldIDs(d.HeldMessages("mac", i18n.En)["s1"]); !slices.Equal(got, []string{"sched-1"}) {
		t.Fatalf("held = %v, want [sched-1]", got)
	}
}

func TestInteractionHeldOpRetriesAfterBusyOnTurnResume(t *testing.T) {
	store := newHeldMem()
	d, _ := heldDevices(t, store, time.Hour)
	var pending atomic.Bool
	pending.Store(true)
	d.opts.InteractionPending = func(machine, session string) bool {
		return machine == "mac" && session == "s1" && pending.Load()
	}
	var busy atomic.Bool
	busy.Store(true)
	var attempts atomic.Int32
	node := &heldNode{
		answer: func(params map[string]any) (any, error) {
			attempts.Add(1)
			if busy.Load() {
				return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: "session busy", Data: json.RawMessage(`{"delivered":"none"}`)}
			}
			return map[string]any{"ok": true}, nil
		},
	}
	up := make(chan struct{})
	machine := laterMachine(t, d, "mac", "Example Mac", node, up)
	close(up)
	eventually(t, 5*time.Second, "session listed", func() bool {
		_, listed := machine.session("s1")
		return listed
	})

	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"session_id": "s1", "client_msg_id": "held-after-question", "text": "Queued while asking"})
	out, err := d.CallNode(ctx, "mac", assistantwire.DeviceAssistantSend, raw)
	var receipt struct{ Queued bool }
	if err != nil || json.Unmarshal(out, &receipt) != nil || !receipt.Queued {
		t.Fatalf("hold failed: %s, %v", out, err)
	}

	// Owner answers the question and the runtime resumes working immediately.
	pending.Store(false)
	node.setStatus("s1", proto.StatusWorking)
	eventually(t, 5*time.Second, "session working", func() bool {
		row, ok := machine.session("s1")
		return ok && row.Status == proto.StatusWorking
	})
	d.heldWake("mac")
	heldIdle(t, d)

	// The busy refusal must keep the op waiting rather than permanently failing it as refused.
	rows := store.all()
	if len(rows) != 1 || rows[0].State != managerstore.HeldWaiting || rows[0].Failure != "" {
		t.Fatalf("after busy refusal: rows = %+v, want single HeldWaiting with empty Failure", rows)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}

	// While still working, subsequent wakes wait for idle instead of hammering the node.
	d.heldWake("mac")
	heldIdle(t, d)
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts while working = %d, want 1", got)
	}

	// Once the session turns idle, the held op delivers cleanly.
	busy.Store(false)
	node.setStatus("s1", proto.StatusIdle)
	eventually(t, 5*time.Second, "held op delivered after idle", func() bool {
		return len(store.all()) == 0
	})
	heldIdle(t, d)
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts after idle = %d, want 2", got)
	}
}

func TestCancelPendingAgentSendsOnlyWithdrawsWaitingAutomation(t *testing.T) {
	store := newHeldMem()
	ctx := t.Context()
	for _, row := range []struct {
		machine, session, id string
		guarded              bool
	}{
		{"box", "one", "agent-send-1", true}, {"box", "one", "agent-send-2", true}, {"box", "two", "agent-send-3", true},
		{"other", "one", "agent-send-4", true}, {"box", "one", "agent-send-owner", false}, {"box", "one", "a2a-message", true},
	} {
		raw, _ := json.Marshal(heldEnvelope{Interaction: row.guarded})
		if _, _, err := store.HoldOperation(ctx, managerstore.HeldOperation{Kind: managerstore.HeldKindMessage, MachineID: row.machine, SessionID: row.session, OpID: row.id, Call: raw, HeldAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	d := newTestDevices(t)
	d.opts.Store = store
	for _, want := range []int{2, 0} {
		if got, err := d.CancelPendingAgentSends(ctx, "box", "one"); err != nil || got != want {
			t.Fatalf("cancelled %d, want %d: %v", got, want, err)
		}
	}
	var ids []string
	for _, op := range store.all() {
		ids = append(ids, op.OpID)
	}
	if !slices.Equal(ids, []string{"agent-send-3", "agent-send-4", "agent-send-owner", "a2a-message"}) {
		t.Fatalf("remaining %v", ids)
	}
}
