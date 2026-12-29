// Package channels defines the typed messages shared by the assistant's collaboration routes.
package channels

import "time"

const (
	Info   = "info"
	Triage = "triage"
)

type RoutePolicy struct {
	PreferAssigned  bool
	UseLegacyOrigin bool
}

type Signal struct {
	Kind, Todo, Key        string
	Report, To             string
	SupervisorUp, HasCards bool
}

type Supervision[P any] struct {
	Signal  Signal
	Payload P
}

type Inbox[P any] struct {
	Signal  Signal
	Payload P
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

type SignalDescriptor struct {
	Kind               string
	KeyBuilder         func(Signal) string
	Level              string
	Urgent             bool
	Immediate          bool
	DefaultRoutePolicy RoutePolicy
}

type SignalRegistry struct {
	byKind   map[string]SignalDescriptor
	fallback SignalDescriptor
}

// NewSignalRegistry registers the properties of every persisted signal kind.
// An older or newer kind without a descriptor keeps the normal digest policy.
func NewSignalRegistry() SignalRegistry {
	r := SignalRegistry{byKind: make(map[string]SignalDescriptor), fallback: SignalDescriptor{
		Level: Triage, DefaultRoutePolicy: RoutePolicy{PreferAssigned: true, UseLegacyOrigin: true},
	}}
	add := func(kind string, urgent, immediate bool, key func(Signal) string) {
		d := r.fallback
		d.Kind, d.Urgent, d.Immediate, d.KeyBuilder = kind, urgent, immediate, key
		r.byKind[kind] = d
	}
	add("worker_stopped", false, false, nil)
	add("worker_fault", true, true, func(s Signal) string {
		// Escalation to Main must not replace the supervisor's undelivered fault.
		if s.SupervisorUp {
			return "@origin"
		}
		return ""
	})
	add("worker_input", true, true, func(s Signal) string {
		if s.Report == "" {
			if s.SupervisorUp {
				return "@" + s.Key + "@origin"
			}
			return "@" + s.Key
		}
		return ":" + s.Report
	})
	add("check_due", false, false, nil)
	add("todo_ready", true, true, nil)
	add("parent_closeout", true, true, nil)
	add("accepted", true, true, nil)
	add("ready_for_main_closeout", true, true, nil)
	// Different child decisions and different delivery updates can be pending together.
	byOccurrence := func(s Signal) string { return "@" + s.Key }
	add("main_reviewed", true, true, byOccurrence)
	add("delivery_update", false, false, byOccurrence)
	return r
}

func (r SignalRegistry) Describe(s Signal) SignalDescriptor {
	d, ok := r.byKind[s.Kind]
	if !ok {
		d = r.fallback
		d.Kind = s.Kind
	}
	return d
}

func (d SignalDescriptor) TaskKey(s Signal) string {
	base := s.Todo + "|" + d.Kind
	if s.SupervisorUp && s.Report != "" {
		return base + ":" + s.Report + "@origin"
	}
	if d.KeyBuilder != nil {
		return base + d.KeyBuilder(s)
	}
	return base
}

// DueAt applies the optional recipient hold to a signal's gather deadline. Spacing between two messages is the
// recipient's own (its batch or cooldown, held in batchUntil), never one shared by every recipient.
func (d SignalDescriptor) DueAt(at, notBefore, batchUntil time.Time, gather time.Duration) time.Time {
	due := at.Add(gather)
	if d.Kind == "ready_for_main_closeout" || d.Kind == "main_reviewed" || d.Kind == "worker_input" || d.Kind == "worker_fault" {
		due = at
	}
	if notBefore.After(due) {
		due = notBefore
	}
	if !d.Immediate && batchUntil.After(due) {
		due = batchUntil
	}
	return due
}
