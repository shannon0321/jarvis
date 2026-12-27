// Package supervisioninput controls admission of internal messages that need
// an idle turn. Only supervision can opt into joining a running turn.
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

// With marks an internal send. allowMidTurn is the manager's
// supervision_mid_turn parameter.
func With(ctx context.Context, src *proto.MessageSource, allowMidTurn bool) context.Context {
	if src == nil || src.Kind != proto.SourceSupervision && src.Kind != proto.SourceRollover {
		return ctx
	}
	m := betweenTurns
	if src.Kind == proto.SourceSupervision && allowMidTurn {
		m = midTurn
	}
	return context.WithValue(ctx, key{}, m)
}

// Is reports whether ctx carries a supervision or rollover input.
func Is(ctx context.Context) bool { return of(ctx) != 0 }

// WaitsForIdle keeps handoff requests between turns. Supervision can join
// a running turn only when both the manager and the agent allow it.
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
