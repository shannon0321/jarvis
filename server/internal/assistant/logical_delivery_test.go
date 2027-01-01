package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLogicalInputReconciliationRetriesWhileTheSendHoldsTheFence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const machine, session, client = "server", "main-chat", "owner"
		var warnings []string
		f := newFakeHub().withMachine()
		d := todoTestDB(t)
		s := New(Options{Hub: f, Store: func() Store { return d }, Logf: func(format string, args ...any) {
			if strings.Contains(format, "segment operation awaits reconciliation") {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			}
		}})
		ctx := t.Context()
		if err := d.AdoptConversation(ctx, machine, session, "root", "codex", "h1"); err != nil {
			t.Fatal(err)
		}
		sends := 0
		f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
			sends++
			// Native application can be recorded before the RPC returns and
			// releases WithConversationEpoch's read fence.
			if err := d.ObserveConversationInput(ctx, machine, session, client, 1, true); err != nil {
				return nil, err
			}
			s.logicalSweep(ctx)
			synctest.Wait()
			row, err := d.ConversationUnresolvedInput(ctx, machine, session)
			if err != nil || row == nil || !row.Applied || row.ClientMsgID != client {
				t.Errorf("input lost while the fence was held: %+v, %v", row, err)
			}
			return map[string]bool{"ok": true, "queued": true}, nil
		})
		body := json.RawMessage(`{"session_id":"main-chat","client_msg_id":"owner","text":"hello"}`)
		if _, handled, err := s.logicalCall(ctx, machine, DeviceAssistantSend, body); err != nil || !handled {
			t.Fatalf("send: handled=%t, err=%v", handled, err)
		}
		s.logicalSweep(ctx)
		synctest.Wait()
		state, err := d.ConversationInputState(ctx, machine, session, client)
		t.Logf("reconciliation warnings=%d, physical sends=%d, final input=%s", len(warnings), sends, state)
		if err != nil || state != "accepted" || sends != 1 {
			t.Errorf("receipt did not settle exactly once: %v", err)
		}
		if len(warnings) != 0 {
			t.Errorf("ordinary input application logged a reconciliation warning: %q", warnings)
		}
	})
}

func TestLogicalReconciliationReportsAnUnfinishedSwitch(t *testing.T) {
	s, _, d, c := logicalPair(t, "codex")
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var warnings []string
		s.logf = func(format string, args ...any) {
			if strings.Contains(format, "segment operation awaits reconciliation") {
				warnings = append(warnings, fmt.Sprintf(format, args...))
			}
		}
		s.fleet.mu.Lock()
		s.ixMapLocked()["approval"] = &pending{ix: proto.Interaction{
			ID: "approval", MachineID: c.MachineID, SessionID: c.SessionID,
		}}
		s.fleet.mu.Unlock()

		next := managerstore.ConversationSwitch{
			OperationID: "next", ExpectedEpoch: c.Epoch, SourceSegment: "one", Request: json.RawMessage(`{}`),
		}
		if err := d.BeginConversationSwitch(ctx, c.MachineID, c.SessionID, next); !errors.Is(err, managerstore.ErrConversationSwitchBusy) {
			t.Errorf("competing switch was not refused as unfinished: %v", err)
		}
		s.logicalSweep(ctx)
		synctest.Wait()
		saved, err := d.LogicalConversation(ctx, c.MachineID, c.SessionID)
		if err != nil || saved == nil || saved.Switch == nil || saved.Switch.OperationID != c.Switch.OperationID || saved.Switch.Phase != "prepared" || saved.Epoch != c.Epoch {
			t.Fatalf("blocked operation lost its fence: %+v, %v", saved, err)
		}
		t.Logf("reconciliation warnings=%d, switch phase=%s, epoch=%d", len(warnings), saved.Switch.Phase, saved.Epoch)
		if len(warnings) != 1 || !strings.Contains(warnings[0], "conversation switch is unfinished") {
			t.Errorf("missing unfinished switch diagnostic: %q", warnings)
		}
	})
}

func TestReservedInputSurvivesManagerInterruption(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	raw := json.RawMessage(`{"session_id":"side-chat","client_msg_id":"first","text":"first"}`)
	if _, _, err := s.logicalCall(ctx, "server", DeviceAssistantSend, raw); err != nil {
		t.Fatal(err)
	}
	c = activatePair(t, d)
	if row, err := d.ClaimConversationInput(ctx, "server", c.SessionID, c.Epoch); err != nil || row == nil {
		t.Fatalf("reserve: %v %v", row, err)
	}
	sends := 0
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) { sends++; return map[string]bool{"ok": true}, nil })
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if pending, err := d.ConversationInputPending(ctx, "server", c.SessionID); err != nil || pending || sends != 1 {
		t.Fatalf("sends=%d pending=%t err=%v", sends, pending, err)
	}
}

func TestReservedPreparationSurvivesManagerInterruption(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHandover(t)
		defer func() { time.Sleep(time.Second); synctest.Wait() }()
		h.askBrief()
		h.saveBrief()
		h.switches()
		ctx := t.Context()
		c, err := h.store.LogicalConversation(ctx, "server", handoverMain)
		if err != nil {
			t.Fatal(err)
		}
		if won, err := h.store.ClaimConversationPreparation(ctx, "server", handoverMain, c.Switch.OperationID); err != nil || !won {
			t.Fatalf("reserve: %v %v", won, err)
		}
		if err := h.s.advanceLogicalConversation(ctx, h.store, c); err != nil {
			t.Fatal(err)
		}
		next, err := h.store.LogicalConversation(ctx, "server", handoverMain)
		if err != nil || next.Epoch != 2 {
			t.Fatalf("preparation did not resume: epoch=%d err=%v", next.Epoch, err)
		}
	})
}

func TestLogicalRelayWaitsForPhysicalReceipt(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	msg := relayMsg{Tool: superviseTool, OnceID: "notice", Text: "review", From: superviseTool}
	if err := s.deliverRelay(ctx, "server", c.SessionID, msg); err == nil {
		t.Error("queued relay was acknowledged")
	}
	c = activatePair(t, d)
	sends := 0
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) { sends++; return nil, context.DeadlineExceeded })
	accepted := false
	f.answerNode("assistant.segment.input", func(string, json.RawMessage) (any, error) {
		return map[string]bool{"accepted": true, "applied": accepted}, nil
	})
	if err := s.drainLogicalInput(ctx, d, c); err != context.DeadlineExceeded {
		t.Fatalf("lost reply: %v", err)
	}
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if pending, _ := d.ConversationInputPending(ctx, "server", c.SessionID); !pending || sends != 1 {
		t.Fatalf("missing receipt: pending=%t sends=%d", pending, sends)
	}
	accepted = true
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if pending, _ := d.ConversationInputPending(ctx, "server", c.SessionID); pending || sends != 1 {
		t.Fatalf("receipt: pending=%t sends=%d", pending, sends)
	}
}

type segmentProofDevices struct {
	*fleetDevs
	grants, proof bool
}

func (d segmentProofDevices) NodeAnnounced(_ string, capability string) bool {
	return capability == nodeproto.SegmentDispatch && d.grants || capability == nodeproto.SegmentNativeInput && d.proof
}

func TestSegmentDispatchNegotiatesNativeProofBeforeAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, engine                   string
		grants, proof, blocked, queued bool
	}{
		{"no grants", "codex", false, false, false, false},
		{"unbound node", "codex", true, false, true, false},
		{"unbound alias", "codex|runtime:side", true, false, true, false},
		{"bound native", "codex", true, true, false, true},
		{"bound alias", "codex|runtime:side", true, true, false, true},
		{"other engine", "claude", true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, d, _ := historyFixture(t)
			ctx := t.Context()
			if err := d.AdoptConversation(ctx, "server", "main-chat", "root", tc.engine, "h1"); err != nil {
				t.Fatal(err)
			}
			dev := segmentProofDevices{newFleetDevs(), tc.grants, tc.proof}
			s.devs = &logicalDevices{s: s, Devices: dev}
			grants, sends := 0, 0
			dev.add("server", "computer").call = func(method string, raw json.RawMessage) (any, error) {
				switch method {
				case "assistant.segment.input":
					grants++
					var request struct {
						RequireNative bool `json:"require_native"`
					}
					if json.Unmarshal(raw, &request) != nil || request.RequireNative != tc.queued {
						t.Errorf("unexpected grant policy: %s", raw)
					}
					return assistantwire.SegmentReceipt{SessionID: "main-chat", DispatchID: "grant"}, nil
				case DeviceSessionSend:
					sends++
					return map[string]bool{"ok": true}, nil
				}
				return nil, fmt.Errorf("unexpected %s", method)
			}
			out, handled, err := s.logicalCall(ctx, "server", DeviceSessionSend, json.RawMessage(`{"session_id":"main-chat","client_msg_id":"input","text":"test"}`))
			state, readErr := d.ConversationInputState(ctx, "server", "main-chat", "input")
			t.Logf("grants=%d sends=%d state=%q err=%v", grants, sends, state, err)
			if !handled || readErr != nil {
				t.Fatalf("handled=%v read=%v", handled, readErr)
			}
			if tc.blocked {
				if !refusedWith(err, proto.CodeNodeOutdated) || !logicalNotTaken(err) || grants != 0 || sends != 0 || state != "" {
					t.Fatalf("unbound operation admitted: %s %v", out, err)
				}
				return
			}
			if err != nil || sends != 1 || (grants == 1) != tc.grants || tc.queued && state != "sending" || !tc.queued && state != "accepted" {
				t.Fatalf("unexpected send result %s: %v", out, err)
			}
		})
	}
}

func TestDefiniteSegmentGrantRefusalCannotDispatchAfterUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name, engine string
		downgrade    bool
	}{
		{"runtime lacks segment outcomes", "codex|runtime:side", false},
		{"node downgraded after reservation", "codex", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, d, _ := historyFixture(t)
			ctx := t.Context()
			const machine, session, client = "server", "lead-chat", "original"
			if err := d.AdoptConversation(ctx, machine, session, "root", tc.engine, "h1"); err != nil {
				t.Fatal(err)
			}
			dev := &segmentProofDevices{newFleetDevs(), true, true}
			s.devs = &logicalDevices{s: s, Devices: dev}
			ready, sends := false, 0
			dev.add(machine, "computer").call = func(method string, raw json.RawMessage) (any, error) {
				switch method {
				case "assistant.segment.input":
					if !ready {
						return nil, segmentPeerOutdated(ctx)
					}
					return assistantwire.SegmentReceipt{SessionID: session, DispatchID: "supported"}, nil
				case DeviceSessionSend:
					sends++
					return map[string]bool{"ok": true}, nil
				}
				return nil, fmt.Errorf("unexpected %s", method)
			}
			if tc.downgrade {
				s.logical.send = func(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, input *managerstore.ConversationInput, h mainHandoff, reply *json.RawMessage) error {
					dev.proof = false
					return s.sendReservedInput(ctx, st, c, input, h, reply)
				}
			}
			body, _ := json.Marshal(map[string]string{"session_id": session, "client_msg_id": client, "text": "test"})
			_, handled, err := s.logicalCall(ctx, machine, DeviceSessionSend, body)
			if !handled || !refusedWith(err, proto.CodeNodeOutdated) || !logicalNotTaken(err) {
				t.Fatalf("expected a definite refusal: handled=%t err=%v", handled, err)
			}
			state := func() string {
				t.Helper()
				value, err := d.ConversationInputState(ctx, machine, session, client)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			before := state()
			ready, dev.proof = true, true
			next := New(Options{Hub: f, Store: func() Store { return d }, Logf: testLogf(t)})
			next.devs = &logicalDevices{s: next, Devices: dev}
			c, err := d.LogicalConversation(ctx, machine, session)
			if err != nil || c == nil {
				t.Fatalf("reload: %+v %v", c, err)
			}
			if err := next.drainLogicalInput(ctx, d, c); err != nil {
				t.Fatal(err)
			}
			after := state()
			t.Logf("node_outdated delivered=none state=%s after restart=%s sends=%d", before, after, sends)
			if before != "rejected" || after != before || sends != 0 || next.settings(ctx).Main != "main-chat" {
				t.Fatal("a refused input survived as dispatchable work or changed Main")
			}
		})
	}
}

func TestPreparedCodexSwitchChecksReplacementBeforeRetirement(t *testing.T) {
	s, _, d, c := logicalPair(t, "codex")
	dev := segmentProofDevices{newFleetDevs(), true, false}
	dev.add("server", "old node")
	s.devs = &logicalDevices{s: s, Devices: dev}
	err := s.advanceLogicalConversation(t.Context(), d, c)
	op, readErr := d.ConversationSwitch(t.Context(), c.MachineID, c.SessionID, c.Switch.OperationID)
	if !refusedWith(err, proto.CodeNodeOutdated) || readErr != nil || op.Phase != "rejected" || len(dev.callsTo("server", "assistant.segment.retire")) != 0 {
		t.Fatalf("old node took source: %+v %v %v", op, err, readErr)
	}
}

func TestNativeCodexApplicationRequiresTheActiveDispatch(t *testing.T) {
	for _, method := range []string{DeviceSessionSend, DeviceAssistantSend} {
		t.Run(method, func(t *testing.T) {
			s, f, d, _ := logicalPair(t, "codex")
			ctx := t.Context()
			const machine, root = "server", "side-chat"
			if method == DeviceAssistantSend {
				setSettings(t, s, func(cfg *Settings) { cfg.Main = root })
			}
			body := json.RawMessage(`{"session_id":"side-chat","client_msg_id":"original","text":"same words"}`)
			if _, handled, err := s.logicalCall(ctx, machine, method, body); err != nil || !handled {
				t.Fatalf("queue: %v", err)
			}
			c := activatePair(t, d)
			head, err := d.ClaimConversationInput(ctx, machine, root, c.Epoch)
			if err != nil || head == nil {
				t.Fatalf("claim: %+v %v", head, err)
			}
			if won, err := d.DispatchConversationInput(ctx, machine, root, head.ClientMsgID, c.Epoch, "exact"); err != nil || !won {
				t.Fatalf("dispatch: %v", err)
			}
			stale := *c
			stale.Epoch--
			if err := s.drainLogicalInput(ctx, d, &stale); !errors.Is(err, managerstore.ErrConversationEpoch) {
				t.Fatalf("stale epoch could reconcile an input: %v", err)
			}
			for _, event := range []string{"session.echo", proto.EventTurnStarted} {
				s.NodeEvent(machine, event, json.RawMessage(`{"session_id":"target-chat","client_msg_id":"original","line":"same","turn":1}`))
				row, err := d.ConversationUnresolvedInput(ctx, machine, root)
				if err != nil || row == nil || row.Applied || row.Accepted {
					t.Errorf("%s promoted a hint: %+v %v", event, row, err)
				}
			}
			var receipt assistantwire.SegmentReceipt
			f.answerNode("assistant.segment.input", func(_ string, _ json.RawMessage) (any, error) { return receipt, nil })
			f.answerNode(method, func(string, json.RawMessage) (any, error) { t.Fatal("resent input"); return nil, nil })
			// A prior Manager may have stored an echo as applied before exiting.
			if err := d.ObserveConversationInput(ctx, machine, root, head.ClientMsgID, c.Epoch, true); err != nil {
				t.Fatal(err)
			}
			for _, proof := range []assistantwire.SegmentReceipt{
				{Accepted: true, Applied: true},
				{Accepted: true, Applied: true, DispatchID: "old-epoch", SessionID: "target-chat"},
				{Accepted: true, Applied: true, DispatchID: "exact", SessionID: "other-thread"},
				{Accepted: true, Applied: true, DispatchID: "exact", SessionID: "target-chat"},
			} {
				receipt = proof
				if err := s.drainLogicalInput(ctx, d, c); err != nil {
					t.Fatal(err)
				}
				now, err := d.LogicalConversation(ctx, machine, root)
				want := proof.DispatchID == "exact" && proof.SessionID == "target-chat"
				if err != nil || (now.Switch == nil) != want || now.Segments[0].ClosePending != want || now.Epoch != c.Epoch {
					t.Fatalf("proof=%+v released source=%v, err=%v", proof, now.Switch == nil, err)
				}
			}
		})
	}
}

func TestUnknownFirstInputKeepsItsOriginalDispatchAndQueuePosition(t *testing.T) {
	s, f, d, _ := logicalPair(t, "codex")
	ctx := t.Context()
	const machine, session = "server", "side-chat"
	for _, id := range []string{"first", "next"} {
		raw, _ := json.Marshal(map[string]string{"session_id": session, "client_msg_id": id, "text": id})
		if _, handled, err := s.logicalCall(ctx, machine, DeviceAssistantSend, raw); err != nil || !handled {
			t.Fatalf("queue %q: %v", id, err)
		}
	}
	c := activatePair(t, d)
	head, err := d.ClaimConversationInput(ctx, machine, session, c.Epoch)
	if err != nil || head == nil || head.ClientMsgID != "first" {
		t.Fatalf("head: %+v %v", head, err)
	}
	head.DispatchID = "original-dispatch"
	if won, err := d.DispatchConversationInput(ctx, machine, session, head.ClientMsgID, c.Epoch, head.DispatchID); err != nil || !won {
		t.Fatalf("dispatch: %t %v", won, err)
	}
	if err := d.ResolveConversationDelivery(ctx, machine, session, *head, c.Switch.OperationID, "in_doubt"); err != nil {
		t.Fatal(err)
	}
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
		t.Fatal("a receipt lookup dispatched input")
		return nil, nil
	})
	var receipt assistantwire.SegmentReceipt
	f.answerNode("assistant.segment.input", func(_ string, raw json.RawMessage) (any, error) {
		var p map[string]string
		if json.Unmarshal(raw, &p) != nil || p["session_id"] != "target-chat" || p["dispatch_id"] != head.DispatchID || p["client_msg_id"] != head.ClientMsgID {
			t.Fatalf("wrong identity: %s", raw)
		}
		return receipt, nil
	})
	for _, phase := range []string{"unknown", "admitted", "applied"} {
		receipt.Accepted, receipt.Applied = phase != "unknown", phase == "applied"
		receipt.SessionID, receipt.DispatchID = "target-chat", head.DispatchID
		current, err := d.LogicalConversation(ctx, machine, session)
		if err != nil || current.Switch == nil || current.Switch.Phase != "in_doubt" || current.Epoch != c.Epoch {
			t.Fatalf("lost fence: %+v %v", current, err)
		}
		if err := s.advanceLogicalConversation(ctx, d, current); err != nil {
			t.Fatal(err)
		}
		first, err := d.ConversationInputState(ctx, machine, session, head.ClientMsgID)
		if err != nil || !receipt.Applied && first != "in_doubt" || receipt.Applied && first != "accepted" {
			t.Fatalf("%s first=%q: %v", phase, first, err)
		}
		next, err := d.ConversationInputState(ctx, machine, session, "next")
		if err != nil || next != "queued" {
			t.Fatalf("%s next=%q: %v", phase, next, err)
		}
		t.Logf("%s: first=%s next=%s", phase, first, next)
	}
}

func TestLogicalNativeQueueIsNotApplication(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	raw := json.RawMessage(`{"session_id":"side-chat","client_msg_id":"owner","text":"first"}`)
	if _, _, err := s.logicalCall(ctx, "server", DeviceAssistantSend, raw); err != nil {
		t.Fatal(err)
	}
	c = activatePair(t, d)
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true, "queued": true}, nil })
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if pending, _ := d.ConversationInputPending(ctx, "server", c.SessionID); !pending {
		t.Error("native queue admission settled a handoff")
	}
	for _, id := range []string{"side-chat", "target-chat"} {
		turn, _ := json.Marshal(proto.TurnBoundary{SessionID: id, Turn: 1, ClientMessageID: "owner"})
		s.NodeEvent("server", proto.EventTurnStarted, turn)
		row, err := d.ConversationUnresolvedInput(ctx, "server", c.SessionID)
		if err != nil || row == nil || row.Applied != (id == "target-chat") {
			t.Fatalf("application on %s: %+v %v", id, row, err)
		}
	}
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if pending, _ := d.ConversationInputPending(ctx, "server", c.SessionID); pending {
		t.Fatal("applied input still pending")
	}
}

// The first manager recorded dispatch and disappeared before the node took it.
// Only an explicit fence can release the same head. A missing receipt cannot.
func TestLogicalDispatchSurvivesLostGrantAndReply(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	raw := json.RawMessage(`{"session_id":"side-chat","client_msg_id":"owner","text":"first"}`)
	if _, _, err := s.logicalCall(ctx, "server", DeviceAssistantSend, raw); err != nil {
		t.Fatal(err)
	}
	c = activatePair(t, d)
	head, err := d.ClaimConversationInput(ctx, "server", c.SessionID, c.Epoch)
	if err != nil || head == nil {
		t.Fatalf("reserve: %+v %v", head, err)
	}
	if won, err := d.DispatchConversationInput(ctx, "server", c.SessionID, head.ClientMsgID, c.Epoch, "saved"); err != nil || !won {
		t.Fatalf("dispatch: %t %v", won, err)
	}
	receipt := map[string]bool{}
	f.answerNode("assistant.segment.input", func(_ string, raw json.RawMessage) (any, error) {
		var p struct {
			Dispatch string `json:"dispatch_id"`
		}
		if json.Unmarshal(raw, &p) != nil || p.Dispatch != "saved" {
			t.Errorf("wrong dispatch: %s", raw)
		}
		return receipt, nil
	})
	sends := 0
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) { sends++; return map[string]bool{"ok": true}, nil })
	drain := func() {
		t.Helper()
		if err := s.drainLogicalInput(ctx, d, c); err != nil {
			t.Fatal(err)
		}
	}
	drain()
	if row, _ := d.ConversationUnresolvedInput(ctx, "server", c.SessionID); row == nil || row.DispatchID != "saved" || sends != 0 {
		t.Fatalf("missing receipt released grant: %+v sends=%d", row, sends)
	}
	receipt["undispatched"] = true
	drain()
	drain()
	if state, err := d.ConversationInputState(ctx, "server", c.SessionID, "owner"); state != "accepted" || err != nil || sends != 1 {
		t.Fatalf("fenced attempt: state=%s sends=%d err=%v", state, sends, err)
	}
}

func TestLogicalWakeWaitsForApplicationWithoutResending(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	params := sendParamsWithInputID(c.SessionID, "Wake", "wake-id")
	attempts := 0
	wake := func() error {
		return s.deliverNamed(ctx, "server", params, func() error {
			attempts++
			raw, _ := json.Marshal(params)
			_, _, err := s.logicalCall(ctx, "server", DeviceSessionSend, raw)
			return err
		})
	}
	for range 2 {
		if err := wake(); !errors.Is(err, errLogicalPending) {
			t.Fatalf("unapplied wake: %v", err)
		}
	}
	c = activatePair(t, d)
	f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if err := wake(); err != nil || attempts != 1 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestLogicalInputKeepsImageAfterHandover(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	data := strings.Repeat("A", 1400000)
	raw, _ := json.Marshal(map[string]any{"session_id": c.SessionID, "client_msg_id": "image", "text": "see image", "images": []map[string]string{{"data": data}}})
	if _, _, err := s.logicalCall(ctx, "server", DeviceAssistantSend, raw); err != nil {
		t.Fatal(err)
	}
	c = activatePair(t, d)
	f.answerNode(DeviceAssistantSend, func(_ string, body json.RawMessage) (any, error) {
		var p struct{ Images []struct{ Data string } }
		if json.Unmarshal(body, &p) != nil || len(p.Images) != 1 || p.Images[0].Data != data {
			t.Error("image payload changed")
		}
		return map[string]bool{"ok": true}, nil
	})
	if err := s.drainLogicalInput(ctx, d, c); err != nil {
		t.Fatal(err)
	}
}

func TestLogicalCancelledInputDoesNotReplayOrConsumeHandoff(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	for _, id := range []string{"cancel", "next"} {
		body, _ := json.Marshal(map[string]any{"session_id": c.SessionID, "client_msg_id": id, "text": id})
		if _, _, err := s.logicalCall(ctx, "server", DeviceAssistantSend, body); err != nil {
			t.Fatal(err)
		}
	}
	c = activatePair(t, d)
	var sends []string
	f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Text string }
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		sends = append(sends, p.Text)
		return map[string]bool{"ok": true, "queued": len(sends) == 1}, nil
	})
	f.answerNode("assistant.segment.input", func(string, json.RawMessage) (any, error) { return map[string]bool{"cancelled": true}, nil })
	for range 3 {
		if err := s.drainLogicalInput(ctx, d, c); err != nil {
			t.Fatal(err)
		}
	}
	if state, err := d.ConversationInputState(ctx, "server", c.SessionID, "cancel"); err != nil || state != "cancelled" || len(sends) != 2 || !strings.Contains(sends[1], "fake source summary") || !strings.HasSuffix(sends[1], "next") {
		t.Fatalf("state=%s sends=%v err=%v", state, sends, err)
	}
}

func TestDirectInputFollowsNativeApplicationDuringWork(t *testing.T) {
	s, f, d, _ := historyFixture(t)
	synctest.Test(t, func(t *testing.T) {
		// Let the history writer finish its batched receipt lookups in bubble time.
		defer func() { time.Sleep(time.Second); synctest.Wait() }()
		ctx := t.Context()
		const machine, session = "server", "main-chat"
		if err := d.AdoptConversation(ctx, machine, session, "root", "agy", "h1"); err != nil {
			t.Fatal(err)
		}
		f.setSessions(machine, proto.Session{SessionID: session, Agent: "agy", Assistant: true, Status: proto.StatusWorking})
		f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
			return map[string]bool{"ok": true, "queued": true}, nil
		})
		f.answerNode("assistant.segment.input", func(string, json.RawMessage) (any, error) {
			return map[string]bool{"accepted": true}, nil
		})
		type message struct {
			proto.SessionEchoParams
			Text   string
			Images []proto.Image
		}
		var sent []message
		f.answerNode(DeviceSessionSend, func(_ string, raw json.RawMessage) (any, error) {
			var p message
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			sent = append(sent, p)
			return map[string]bool{"ok": true, "queued": true}, nil
		})
		if _, _, err := s.logicalCall(ctx, machine, DeviceAssistantSend, json.RawMessage(`{"session_id":"main-chat","client_msg_id":"review","text":"Review","message_source":{"kind":"supervision"}}`)); err != nil {
			t.Fatal(err)
		}
		s.running.Store(&ctx)
		for _, id := range []string{"first", "first", "second"} {
			body, _ := json.Marshal(map[string]any{"session_id": session, "client_msg_id": id, "text": id,
				"images": []proto.Image{{Mime: "image/png", Data: "AQID"}}, proto.FeatureDirectUserSend: true})
			out, handled, err := s.logicalCall(ctx, machine, DeviceSessionSend, body)
			var r struct{ OK, Queued bool }
			if err != nil || !handled || json.Unmarshal(out, &r) != nil || !r.OK || !r.Queued {
				t.Fatalf("owner %s: reply=%s err=%v", id, out, err)
			}
			synctest.Wait()
		}
		if len(sent) != 0 {
			t.Fatal("owner input overtook a native receipt")
		}
		for i, id := range []string{"review", "first", "second"} {
			turn, _ := json.Marshal(proto.TurnBoundary{SessionID: session, ClientMessageID: id, Turn: uint32(i + 1)})
			s.NodeEvent(machine, proto.EventTurnStarted, turn)
			synctest.Wait()
			if state, err := d.ConversationInputState(ctx, machine, session, id); state != "accepted" || err != nil || len(sent) != min(i+1, 2) {
				t.Fatalf("after %s: state=%s sent=%v err=%v", id, state, sent, err)
			}
		}
		for i, id := range []string{"first", "second"} {
			p := sent[i]
			if p.SessionID != session || p.ClientMsgID != id || p.Text != id || len(p.Images) != 1 || p.Images[0].Data != "AQID" || p.Images[0].Mime != "image/png" {
				t.Fatalf("input %d changed: %+v", i, p)
			}
		}
	})
}

func TestDirectInputSurvivesBusySegmentUntilTurnEnd(t *testing.T) {
	for _, refusal := range []string{"assistant.segment.restore", DeviceSessionSend} {
		t.Run(refusal, func(t *testing.T) {
			s, _, d, _ := logicalPair(t, "codex")
			c := activatePair(t, d)
			synctest.Test(t, func(t *testing.T) {
				defer func() { time.Sleep(time.Second); synctest.Wait() }()
				ctx := t.Context()
				if err := d.ResolveConversationSwitch(ctx, c.MachineID, c.SessionID, "operation", "accepted", ""); err != nil {
					t.Fatal(err)
				}
				working := true
				var sent int
				devices := newFleetDevs()
				s.devs = &logicalDevices{Devices: devices, s: s}
				devices.add(c.MachineID, "Computer").call = func(method string, raw json.RawMessage) (any, error) {
					if method == refusal && working {
						return nil, logicalRefusal(ctx, "busy")
					}
					if method == DeviceSessionSend {
						var p proto.SessionEchoParams
						if json.Unmarshal(raw, &p) != nil || p.SessionID != "target-chat" || p.ClientMsgID != "follow" {
							t.Errorf("wrong target: %s", raw)
						}
						sent++
					}
					return map[string]bool{"ok": true}, nil
				}
				s.running.Store(&ctx)
				body := json.RawMessage(`{"session_id":"side-chat","client_msg_id":"follow","text":"Follow up","direct_user_send":true}`)
				out, _, err := s.logicalCall(ctx, c.MachineID, DeviceSessionSend, body)
				var reply struct{ Queued bool }
				if err != nil || json.Unmarshal(out, &reply) != nil || !reply.Queued {
					t.Fatalf("busy at %s: reply=%s err=%v", refusal, out, err)
				}
				synctest.Wait()
				if state, err := d.ConversationInputState(ctx, c.MachineID, c.SessionID, "follow"); err != nil || state != "queued" || sent != 0 {
					t.Fatalf("before turn end: state=%s sent=%d err=%v", state, sent, err)
				}
				working = false
				if refusal == DeviceSessionSend {
					s.NodeEvent(c.MachineID, proto.EventTurnEnded, json.RawMessage(`{"session_id":"target-chat","turn":1}`))
				} else {
					row := proto.Session{SessionID: "target-chat", Assistant: true, Status: proto.StatusIdle}
					row.SetTurnReceipts(&proto.TurnReceipts{Foreground: 1, Cursor: 1, Pending: []proto.TerminalTurn{{
						SessionID: row.SessionID, NativeID: "turn", Cursor: 1, Turn: 1, At: time.Now(),
					}}})
					devices.setSessions(c.MachineID, []proto.Session{row})
					s.NodeEvent(c.MachineID, "sessions.changed", nil)
				}
				synctest.Wait()
				if state, err := d.ConversationInputState(ctx, c.MachineID, c.SessionID, "follow"); err != nil || state != "accepted" || sent != 1 {
					t.Fatalf("after turn end: state=%s sent=%d err=%v", state, sent, err)
				}
			})
		})
	}
}

// Match conversationTransaction's multi-error for SQLite contention while
// the real epoch fence deterministically blocks the first settlement.
type wrappedSettlementStore struct{ *managerstore.Store }

func (s wrappedSettlementStore) ResolveConversationDelivery(ctx context.Context, machine, session string, input managerstore.ConversationInput, operation, outcome string) error {
	if err := s.Store.ResolveConversationDelivery(ctx, machine, session, input, operation, outcome); err != nil {
		return fmt.Errorf("%w: %w", err, errors.New("SQLITE_BUSY"))
	}
	return nil
}

func TestDirectAppliedInputKeepsItsReceiptWhileAnotherCallHoldsTheEpoch(t *testing.T) {
	t.Run("epoch", func(t *testing.T) { testAppliedInputSettlement(t, false) })
	t.Run("wrapped", func(t *testing.T) { testAppliedInputSettlement(t, true) })
}

func testAppliedInputSettlement(t *testing.T, wrapped bool) {
	s, f, d, _ := historyFixture(t)
	if wrapped {
		s.store = func() Store { return wrappedSettlementStore{d} }
	}
	ctx := t.Context()
	const machine, session = "server", "main-chat"
	if err := d.AdoptConversation(ctx, machine, session, "root", "claude", "h1"); err != nil {
		t.Fatal(err)
	}
	var sent int
	f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
		sent++
		return map[string]bool{"ok": true}, nil
	})
	err := d.WithConversationEpoch(ctx, machine, session, 1, func(c *managerstore.LogicalConversation) error {
		body := json.RawMessage(`{"session_id":"main-chat","client_msg_id":"follow","text":"Follow up","direct_user_send":true}`)
		reply, _, err := s.logicalCall(ctx, machine, DeviceSessionSend, body)
		var result struct{ OK bool }
		if err != nil || json.Unmarshal(reply, &result) != nil || !result.OK {
			t.Fatalf("applied input reported as refused: %s %v", reply, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		s.logicalSweep(t.Context())
		synctest.Wait()
		if state, err := d.ConversationInputState(ctx, machine, session, "follow"); err != nil || state != "accepted" || sent != 1 {
			t.Fatalf("settled state=%s sent=%d err=%v", state, sent, err)
		}
	})
}
