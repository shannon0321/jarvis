package supervision

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Only the main conversation's running turn, busy with nothing else, on a computer that takes it, may take a message.
func TestOnlyTheMainConversationsBareRunningTurnTakesAMessage(t *testing.T) {
	t.Parallel()
	if !MidTurnOpen(true, true, false, false, true) {
		t.Fatal("the main conversation's running turn may not take a message")
	}
	for name, args := range map[string][5]bool{
		"another conversation":        {false, true, false, false, true},
		"no turn running":             {true, false, false, false, true},
		"starting":                    {true, true, true, false, true},
		"a card waits on the owner":   {true, true, false, true, true},
		"a node without the contract": {true, true, false, false, false},
	} {
		if MidTurnOpen(args[0], args[1], args[2], args[3], args[4]) {
			t.Errorf("%s: a running turn took a message", name)
		}
	}
}

// A delivery into a running turn is marked on its context and its assistant.send params; any other is not.
func TestAMidTurnDeliveryIsMarkedOnlyWhenItIsOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if MidTurn(WithMidTurn(ctx, false)) || !MidTurn(WithMidTurn(ctx, true)) {
		t.Fatal("WithMidTurn marks the wrong deliveries")
	}
	params := map[string]any{}
	MarkMidTurn(params, false)
	if _, set := params[assistantwire.SupervisionMidTurnParam]; set {
		t.Fatal("a delivery between turns was let into the turn")
	}
	MarkMidTurn(params, true)
	if params[assistantwire.SupervisionMidTurnParam] != true {
		t.Fatalf("params = %v", params)
	}
}
