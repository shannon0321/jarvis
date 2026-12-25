package conditions

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Machines is what authorizing a session's probe asks about the computers.
type Machines interface {
	Canonical(machine string) string
	// Trusted: the assistant may act on machine.
	Trusted(ctx context.Context, machine string) bool
	// Announced: machine's node announced capability.
	Announced(machine, capability string) bool
}

// AuthorizeOn authorizes owner's probes. A probe of another computer is the assistant's alone, never a file probe, and
// only of a computer it trusts; a node probe needs a node that takes them. The probe is bound to its computer and to
// owner's session.
func AuthorizeOn(m Machines, owner Ref, assistant bool) Authorize {
	return func(ctx context.Context, p *Probe) error {
		switch p.Kind {
		case "command", "file", "process", "event":
		default:
			return nil
		}
		if p.Kind == "event" && p.Subject != "session_id" {
			return nil
		}
		machine := owner.Machine
		if p.Machine != "" {
			machine = m.Canonical(p.Machine)
		}
		if machine != owner.Machine && (!assistant || p.Kind == "file" || !m.Trusted(ctx, machine)) {
			return errors.New("this session is not authorized to probe that computer")
		}
		if p.Kind != "event" && !m.Announced(machine, nodeproto.Conditions) {
			return errors.New("the computer does not support condition probes")
		}
		p.Machine, p.Session = machine, owner.Session
		return nil
	}
}

// Round is the round an owner's watches belong to: when the owner joined its to-do, or when the to-do was reopened
// after that. A watch of an earlier round ends with it.
func Round(linked time.Time, reopened *time.Time) string {
	if reopened != nil && reopened.After(linked) {
		linked = *reopened
	}
	return linked.UTC().Format(time.RFC3339Nano)
}

// WakeMessage is the message that wakes w's owner session when w ends.
func WakeMessage(w Watch) string {
	lease := ""
	if w.Probe.Kind == "lease" {
		lease = w.Probe.Target
	}
	return prompts.RenderConditionWake(prompts.ConditionWake{ID: w.ID, State: w.State, Hash: w.StateHash, Lease: lease})
}
