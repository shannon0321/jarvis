package agents

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A message between the owner's own sessions is one envelope of the unified A2A engine (internal/a2aengine) carried
// by the internal runtime binding: the delivery below (the node's socket, a steer into a running turn, the receipt
// it echoes) runs unchanged and at once as the binding, and the engine adds the envelope and its audit. Without the
// external peers' domain the delivery runs alone.

// dispatchInternal carries text from to as one envelope, delivered by deliver.
func (s *Domain) dispatchInternal(ctx context.Context, from, to Ref, sess proto.Session, text string,
	deliver func(context.Context) (a2aengine.Outcome, error)) error {
	b := a2aengine.BindingFunc{Kind: a2awire.BindingInternalRuntime,
		Fn: func(ctx context.Context, _ a2aengine.Envelope) (a2aengine.Outcome, error) { return deliver(ctx) }}
	if s.peers == nil {
		_, err := deliver(ctx)
		return err
	}
	entry := a2aengine.ProjectSession(a2aengine.Session{Machine: to.Machine, Session: to.Session,
		Title: a2aTitle(sess, to), Agent: sess.Agent, Status: sess.Status})
	env := a2aengine.Envelope{From: from.Machine + "/" + from.Session, To: entry.Address, Binding: entry.Binding,
		TrustZone: entry.TrustZone, Message: a2aengine.UserMessage(s.newID(), "", "", text, nil, "")}
	_, err := s.peers.Dispatch(ctx, b, env)
	return err
}
