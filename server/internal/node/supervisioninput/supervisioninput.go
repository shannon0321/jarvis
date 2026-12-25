// Package supervisioninput marks a node send that carries the manager's supervision message and says whether the
// message may go into the conversation's running turn.
package supervisioninput

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type key struct{}

type mode uint8

const (
	betweenTurns mode = iota + 1 // waits for the conversation to be idle
	midTurn                      // the manager lets it into a running turn (assistantwire.SupervisionMidTurnParam)
)

// With marks ctx for a send from message source src when that is a supervision message; allowMidTurn is the manager's
// supervision_mid_turn parameter.
func With(ctx context.Context, src *proto.MessageSource, allowMidTurn bool) context.Context {
	if src == nil || src.Kind != proto.SourceSupervision {
		return ctx
	}
	m := betweenTurns
	if allowMidTurn {
		m = midTurn
	}
	return context.WithValue(ctx, key{}, m)
}

// Is reports whether ctx carries a supervision message.
func Is(ctx context.Context) bool { return of(ctx) != 0 }

// WaitsForIdle reports whether the supervision message ctx carries must wait for the conversation to be idle: the
// manager did not let it into a running turn, or the conversation's agent does not take input mid-turn (absorbs). Any
// other send never waits here.
func WaitsForIdle(ctx context.Context, absorbs bool) bool {
	switch of(ctx) {
	case betweenTurns:
		return true
	case midTurn:
		return !absorbs
	}
	return false
}

func of(ctx context.Context) mode {
	m, _ := ctx.Value(key{}).(mode)
	return m
}
