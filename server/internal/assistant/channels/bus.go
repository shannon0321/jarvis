package channels

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type Endpoint struct {
	MachineID, SessionID string
}

type Command struct {
	From      Endpoint
	Name      string
	Arguments json.RawMessage
}

type Supervision[P any] struct {
	Signal  Signal
	Payload P
}

type Inbox[P any] struct {
	Signal  Signal
	Payload P
}

type A2A struct {
	Command
	Notice HookNotice
}
type Schedule struct {
	Command
	Notice HookNotice
}

type HookNotice struct {
	Session hookwire.SessionContext
	hookwire.Message
}

// Bus publishes hook notices through the typed collaboration channels.
type Bus struct {
	Supervision func(context.Context, Supervision[HookNotice])
	A2A         func(context.Context, A2A)
	Schedule    func(context.Context, Schedule)
	Inbox       func(context.Context, Inbox[HookNotice])
}

// Dispatcher runs a message through its owning domain. Durability, acknowledgments and retry
// remain with the domain that owns the operation.
type Dispatcher[M, R any] func(context.Context, M) (R, error)

func (d Dispatcher[M, R]) Publish(ctx context.Context, message M) (R, error) {
	return d(ctx, message)
}

type SignalEnvelope[P any] interface {
	Body() P
}

func (m Supervision[P]) Body() P { return m.Payload }
func (m Inbox[P]) Body() P       { return m.Payload }

// PublishSignal sends the typed envelope to the shared supervision queue.
func PublishSignal[P any](signal Signal, payload P, receive func(SignalEnvelope[P])) {
	if signal.Kind == "inbox" {
		receive(Inbox[P]{Signal: signal, Payload: payload})
		return
	}
	receive(Supervision[P]{Signal: signal, Payload: payload})
}
