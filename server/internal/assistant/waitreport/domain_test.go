package waitreport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type stubNotifier struct {
	events []proto.MCPWaitKind
}

func (n *stubNotifier) Notify(ev devicewire.NodeEvent) {
	var p proto.MCPWaitEvent
	if json.Unmarshal(ev.Params, &p) == nil {
		n.events = append(n.events, p.Kind)
	}
}

func TestZeroDependenciesIsNoop(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	ctx := d.Start(t.Context(), "mac", "10000000-0000-4000-8000-000000000001", true)
	if From(ctx) != nil || d.Active("10000000-0000-4000-8000-000000000001") {
		t.Fatal("nil notifier should not register reporter")
	}
	d.End(ctx)
}

func TestOutOfOrderStackAndEnd(t *testing.T) {
	t.Parallel()
	notifier := &stubNotifier{}
	d := New(Dependencies{Notifier: func() Notifier { return notifier }})
	const callID = "10000000-0000-4000-8000-000000000002"
	ctx := d.Start(t.Context(), "mac", callID, true)
	if !d.Active(callID) {
		t.Fatal("expected active registration")
	}
	popA := Push(ctx, proto.MCPWaitApproval)
	elicit := d.JoinElicit(context.Background(), callID)
	popB := Push(elicit, proto.MCPWaitAnswer)
	popA()
	popB()
	d.End(ctx)
	if d.Active(callID) {
		t.Fatal("expected registration cleared on End")
	}
	want := []proto.MCPWaitKind{proto.MCPWaitComputer, proto.MCPWaitApproval, proto.MCPWaitAnswer, proto.MCPWaitAnswer, proto.MCPWaitComputer}
	if len(notifier.events) != len(want) {
		t.Fatalf("events = %v, want %v", notifier.events, want)
	}
	for i := range want {
		if notifier.events[i] != want[i] {
			t.Fatalf("events[%d] = %q, want %q (%v)", i, notifier.events[i], want[i], notifier.events)
		}
	}
}
