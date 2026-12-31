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

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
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
