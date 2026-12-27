package harness

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestProcessEndPreservesCompletionOnlyOnConfiguredQuietEvents(t *testing.T) {
	t.Parallel()
	bridge := NewBridge(BridgeHooks{Lifecycle: harnesspolicy.Lifecycle{
		FinishSignal: "settled", PreserveOnIdleReap: true,
	}})
	if !bridge.IsFinishSignal("settled") || bridge.IsFinishSignal("completed") || bridge.IsFinishSignal("") {
		t.Fatal("the bridge did not use the engine's native finish signal")
	}
	completion := bridge.FinishedTurn("settled", true)
	if completion != proto.StatusDone || PublishStatus(completion) != proto.StatusIdle {
		t.Fatalf("completion = %q, published = %q", completion, PublishStatus(completion))
	}
	for _, tt := range []struct {
		name string
		end  ProcessEnd
		want proto.StopCause
	}{
		{name: "reap", end: ProcessReaped, want: proto.StopIdle},
		{name: "quiet exit", end: ProcessExitedQuietly, want: proto.StopUnknown},
		{name: "process loss", end: ProcessLost, want: proto.StopUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			caps := &proto.SessionCapabilities{Send: true}
			row := proto.Session{Status: completion, Capabilities: caps}
			bridge.ProcessEnded(&row, false, tt.end)
			if row.Status != proto.StatusOffline || row.Capabilities.StopCause != tt.want || row.TurnError != "" {
				t.Fatalf("row = %q (%q), error %q", row.Status, row.Capabilities.StopCause, row.TurnError)
			}
			if caps.StopCause != proto.StopUnknown || !row.Capabilities.Send {
				t.Fatal("process end changed shared capabilities or removed sending")
			}
		})
	}
}

func TestQuietProcessEndRequiresVerifiedCompletion(t *testing.T) {
	t.Parallel()
	bridge := NewBridge(BridgeHooks{Lifecycle: harnesspolicy.Lifecycle{
		FinishSignal: "settled", PreserveOnQuietExit: true,
	}})
	for _, tt := range []struct {
		name   string
		signal string
		clean  bool
		active bool
		want   proto.StopCause
	}{
		{name: "success", signal: "settled", clean: true, want: proto.StopIdle},
		{name: "no turn", clean: true},
		{name: "other signal", signal: "completed", clean: true},
		{name: "failed turn", signal: "settled"},
		{name: "active turn", signal: "settled", clean: true, active: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			row := proto.Session{Status: bridge.FinishedTurn(tt.signal, tt.clean), Capabilities: &proto.SessionCapabilities{}}
			bridge.ProcessEnded(&row, tt.active, ProcessExitedQuietly)
			if row.Status != proto.StatusOffline || row.Capabilities.StopCause != tt.want || (row.TurnError != "") != tt.active {
				t.Fatalf("row = %q (%q), error %q", row.Status, row.Capabilities.StopCause, row.TurnError)
			}
		})
	}
}
