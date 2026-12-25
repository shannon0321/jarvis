package supervision

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// MidTurnOpen reports whether a queued supervision message that carries a completion report may go into a
// conversation's running turn now: it is the main conversation, nothing but that turn keeps it busy (not a start, not a
// question or permission waiting on the owner), and its computer takes such a message (nodeproto.SupervisionMidTurn). A
// message whose turn refused it waits for the turn to end.
func MidTurnOpen(isMain, turnActive, starting, blocking, announced bool) bool {
	return isMain && turnActive && !starting && !blocking && announced
}

type midTurnKey struct{}

// WithMidTurn marks ctx, when on, for a supervision message going into a running turn. Such a delivery neither holds
// nor releases the conversation's pushes: the turn it joins may be the owner's, whose answer the owner waits to hear.
func WithMidTurn(ctx context.Context, on bool) context.Context {
	if !on {
		return ctx
	}
	return context.WithValue(ctx, midTurnKey{}, true)
}

// MidTurn reports whether ctx is a supervision delivery into a running turn (WithMidTurn).
func MidTurn(ctx context.Context) bool {
	v, _ := ctx.Value(midTurnKey{}).(bool)
	return v
}

// MarkMidTurn lets, when on, the assistant.send params into the conversation's running turn
// (assistantwire.SupervisionMidTurnParam).
func MarkMidTurn(params map[string]any, on bool) {
	if on {
		params[assistantwire.SupervisionMidTurnParam] = true
	}
}
