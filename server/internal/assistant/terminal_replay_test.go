package assistant

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type disconnectedTurnHub struct{ *fakeHub }

func (h disconnectedTurnHub) Tell(event string, payload any) error {
	if event == devicewire.EventNode {
		return errors.New("disconnected")
	}
	return h.fakeHub.Tell(event, payload)
}

// Two completions precede reconnect. Neither the old row nor its replay can
// end the newer foreground, even if a fresh Manager sees no native start.
func TestNativeTerminalReplayAcrossLogicalRebind(t *testing.T) {
	s, hub, st, _ := logicalPairAt(t, 100, "agy")
	ctx := t.Context()
	at := time.Unix(1600000000, 123).UTC()
	row := proto.Session{SessionID: "target-chat", Status: proto.StatusOffline}
	first := harness.EndTurn(&row, "native-a", proto.LiveAnchor{Turn: 1, ClientMessageID: "one"}, at, false)
	last := harness.EndTurn(&row, "native-b", proto.LiveAnchor{Turn: 3, ClientMessageID: "two"}, at.Add(time.Second), true)
	harness.BeginTurn(&row) // A later foreground was lost without a terminal observation.
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var incoming proto.Session
	if err := json.Unmarshal(raw, &incoming); err != nil {
		t.Fatal(err)
	}
	profile := runtimeadapter.Profile{Runtime: "fixture", Builtin: true, SubagentSeparator: "@", ValidID: proto.ValidLifecycleSession, Now: func() time.Time { return at }}
	rows, _ := profile.Normalize([]proto.Session{incoming})
	if len(rows) != 1 || rows[0].TurnReceipts() == nil {
		t.Fatal("node lost the pending ends")
	}
	projected := rows[0]
	projected.SessionID = "side-chat"
	s.replayTurns("server", projected)
	second := activatePair(t, st)
	offline := New(Options{Hub: disconnectedTurnHub{hub}, Store: func() Store { return st }, Logf: testLogf(t)})
	offline.replayTurns("server", projected)
	// The failed notification must still be publishable on a new Manager.
	if ok, err := st.CommitTerminalTurn(ctx, "server", "side-chat", second.Epoch, first); err != nil || !ok {
		t.Fatalf("stage completion: %t %v", ok, err)
	}
	if err := s.causal.Start(ctx, "server", "side-chat", "later"); err != nil {
		t.Fatal(err)
	}
	s.replayTurns("server", projected)
	again := New(Options{Hub: hub, Store: func() Store { return st }, Logf: testLogf(t)})
	again.replayTurns("server", projected)
	if ok, err := st.CommitTerminalTurn(ctx, "server", "side-chat", second.Epoch-1, proto.TerminalTurn{NativeID: "old", Cursor: 99, At: at.Add(time.Hour)}); err != nil || ok {
		t.Fatalf("retired epoch won: %v %v", ok, err)
	}
	if cause, err := st.CausalState(ctx, "server", "side-chat"); err != nil || !cause.Active || cause.TurnID != "later" {
		t.Fatalf("older receipt closed newer turn: %+v, %v", cause, err)
	}
	stored, err := st.SessionCompletions(ctx)
	if err != nil || !stored[[2]string{"server", "side-chat"}].CompletedAt.Equal(last.At.Truncate(time.Microsecond)) {
		t.Fatalf("watermark = %+v, %v", stored, err)
	}
	var ends []proto.TurnPublication
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for _, msg := range hub.told {
		if msg.event != devicewire.EventNode {
			continue
		}
		var ev devicewire.NodeEvent
		if err := json.Unmarshal(msg.params, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != proto.EventTurnEnded {
			continue
		}
		var end proto.TurnPublication
		if err := json.Unmarshal(ev.Params, &end); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, end)
	}
	if len(ends) != 2 || ends[0].NativeID != first.NativeID || ends[0].Epoch != second.Epoch || ends[0].Cursor != first.Cursor || ends[0].InputSeq != 101 || ends[1].InputSeq != 103 || ends[1].SessionID != "side-chat" || ends[1].ClientMessageID != "two" {
		t.Fatalf("logical replay = %+v", ends)
	}
	ack := proto.TurnAck{SessionID: row.SessionID, Cursor: first.Cursor, NativeID: first.NativeID}
	if !harness.AckTurns(&row, ack) || harness.AckTurns(&row, ack) || len(row.TurnReceipts().Pending) != 1 || row.TurnReceipts().Pending[0] != last {
		t.Fatal("prefix acknowledgement lost the next turn")
	}
}

func TestTrackedInventoryDoesNotInferAnEnd(t *testing.T) {
	ft := newFleetTest(t)
	row := proto.Session{SessionID: "session", Status: proto.StatusWorking}
	row.SetTurnReceipts(&proto.TurnReceipts{})
	ft.sessions("mac", row)
	row.Status = proto.StatusIdle
	ft.sessions("mac", row)
	done := make(chan struct{})
	ft.s.inOrder(func() { close(done) })
	<-done
	got, err := ft.st.SessionCompletions(t.Context())
	if err != nil || len(got) != 0 {
		t.Fatalf("idle inventory manufactured a completion: %+v, %v", got, err)
	}
}
