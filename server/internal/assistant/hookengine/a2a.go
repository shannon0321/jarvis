package hookengine

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// The manager puts the exchanges between Agents to the lifecycle hooks: what one of the owner's Agents sends
// (A2ASend) and what arrives for one (A2AReceived). A rule may refuse or question an exchange, or rewrite its words,
// and nothing else: whom it goes to and the work that raised it stay as they were.

// SendA2A puts the words of p, about to leave session, to the A2ASend rules and returns what to send: the words as
// written, or as a rule rewrote them. The error is why nothing is sent. fits says whether rewritten words can be sent;
// ask puts a rule's question on a card.
func (e *Engine) SendA2A(ctx context.Context, session hookwire.SessionContext, cause hookwire.CausalContext,
	p hookwire.A2APayload, fits func(string) bool, ask Ask) (string, error) {
	text, result, err := e.judgeA2A(ctx, hookwire.A2ASend, session, cause, p, fits)
	if err != nil {
		return "", err
	}
	if ask != nil && (result.Action == hookwire.AskOwner || result.Action == hookwire.AskSupervisor) {
		p.Text = text // the card shows what would be sent
		input, _ := json.Marshal(p)
		if err := ask(ctx, result.Action, result.RuleID, result.HookReason(), input); err != nil {
			return "", err
		}
		return text, nil
	}
	return text, result.Err()
}

// AdmitA2A puts the words of p, which a registered Agent sent, to the A2AReceived rules on their way in and returns
// what to keep of them. The error is why the report is refused.
func (e *Engine) AdmitA2A(ctx context.Context, session hookwire.SessionContext, cause hookwire.CausalContext,
	p hookwire.A2APayload, fits func(string) bool) (string, error) {
	text, result, err := e.judgeA2A(ctx, hookwire.A2AReceived, session, cause, p, fits)
	if err == nil && result.Action == hookwire.Deny {
		err = Refusal(result.RuleID, "refused this report", result.HookReason())
	}
	if err != nil {
		return "", err
	}
	return text, nil
}

// ReceivedA2A tells the observe rules of A2AReceived that a message between the owner's own sessions arrived: no gate
// decides about it, and nothing waits for them.
func (e *Engine) ReceivedA2A(session hookwire.SessionContext, cause hookwire.CausalContext, p hookwire.A2APayload) {
	if e == nil {
		return
	}
	e.evaluator.Watch(a2aInvocation(hookwire.A2AReceived, session, cause, p))
}

func a2aInvocation(event hookwire.Event, session hookwire.SessionContext, cause hookwire.CausalContext, p hookwire.A2APayload) hookwire.Invocation {
	raw, _ := json.Marshal(p)
	return hookwire.Invocation{Plane: hookwire.Manager, Event: event, Session: session, Causal: cause, Payload: raw}
}

// judgeA2A runs the gates of event on p and returns the words they leave.
func (e *Engine) judgeA2A(ctx context.Context, event hookwire.Event, session hookwire.SessionContext,
	cause hookwire.CausalContext, p hookwire.A2APayload, fits func(string) bool) (string, Result, error) {
	if e == nil {
		return p.Text, Result{}, nil
	}
	result, err := e.decide(ctx, a2aInvocation(event, session, cause, p), func(raw json.RawMessage) bool {
		text, ok := hookwire.A2ATransform(p, raw)
		return ok && fits(text)
	})
	if err != nil {
		return "", Result{}, err
	}
	text := p.Text
	if result.TransformPayload != nil {
		text, _ = hookwire.A2ATransform(p, result.TransformPayload)
	}
	return text, Result{result}, nil
}
