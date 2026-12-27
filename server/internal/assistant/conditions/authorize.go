package conditions

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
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
		if p.SessionEvent() {
			id := strings.TrimSpace(p.ID)
			if named, session, qualified := strings.Cut(id, "/"); qualified {
				if named == "" || strings.ContainsFunc(named, func(r rune) bool {
					return unicode.IsSpace(r) || unicode.IsControl(r)
				}) {
					return errors.New("session subject_id must be machine/session_id or a bare session_id")
				}
				target := m.Canonical(named)
				if p.Machine != "" && machine != target {
					return errors.New("machine conflicts with the machine in subject_id")
				}
				machine, id = target, session
			}
			session, err := proto.ParseSessionID(id)
			if err != nil {
				return err
			}
			p.ID = string(session)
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
	wake := prompts.ConditionWake{ID: w.ID, State: w.State, Hash: w.StateHash, Lease: lease}
	if w.Probe.SessionEvent() {
		wake.Session = w.Probe.ID
		if w.Probe.Machine != "" && !strings.Contains(wake.Session, "/") {
			wake.Session = w.Probe.Machine + "/" + wake.Session
		}
		wake.Observation = w.Observation
	}
	return prompts.RenderConditionWake(wake)
}
