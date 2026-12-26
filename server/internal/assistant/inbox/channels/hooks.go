package channels

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/redact"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// The owner's lifecycle hooks judge each message of a channel once: theirs as it comes in, before any of it reaches a
// computer (ChannelReceived), and Persona's as it goes out, before it is split into parts (ChannelSend). A rule refuses
// a message or, by its handler, rewrites its text. Commands and answers to what was asked are not judged.

// Hooks puts a channel message to the owner's lifecycle hooks: what they decide and the rule that did, or why they
// could not judge it. valid says whether a rewritten payload may stand for the one judged.
type Hooks interface {
	Judge(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (hookwire.Decision, string, error)
}

// ErrRefused is a message one of the owner's hooks refused: it is not sent again.
var ErrRefused = errors.New("refused by a hook")

type refusedError struct{ msg string }

func (e refusedError) Error() string { return e.msg }

func (e refusedError) Unwrap() error { return ErrRefused }

// redacted stands for a secret in what a rule sees.
const redacted = "[redacted]"

// judge puts p to the rules of event and returns the text the message goes with. The rules see it with secrets left
// out: a rewrite that leaves that text alone leaves the message as it was.
func (d *Domain) judge(ctx context.Context, event hookwire.Event, session hookwire.SessionContext, cause hookwire.CausalContext,
	p hookwire.ChannelPayload) (string, error) {
	text := p.Text
	p.Text, p.Chat = redact.Strict(p.Text, redacted), redact.Strict(p.Chat, redacted)
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	decision, rule, err := d.hooks.Judge(ctx, hookwire.Invocation{Event: event, Session: session, Causal: cause, Payload: raw},
		func(next json.RawMessage) bool {
			_, ok := hookwire.ChannelTransform(p, next)
			return ok
		})
	if err != nil {
		return "", err
	}
	switch decision.Action {
	case hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor:
		return "", d.refused(ctx, rule, decision.Reason)
	}
	if next, ok := hookwire.ChannelTransform(p, decision.TransformPayload); ok && next != p.Text {
		return next, nil
	}
	return text, nil
}

// refused says which rule refused a message, and why when it said, in the owner's language.
func (d *Domain) refused(ctx context.Context, rule, reason string) error {
	key, args := "assistant-channels_plugin.hook_refused", i18n.Args{"rule": i18n.Verbatim(rule)}
	if reason = textfmt.Clip(textfmt.OneLine(reason), 200); reason != "" && reason != rule {
		key, args["reason"] = "assistant-channels_plugin.hook_refused_why", i18n.Verbatim(reason)
	}
	return refusedError{i18n.T(d.incoming.Language(ctx), key, args)}
}

// receivedCause is where a channel message is from, as its rules see it: the owner when the channel attests it is
// their own request (Message.Owner), outside content otherwise. The turn it starts records its own lineage.
func receivedCause(id string, m channel.Message) hookwire.CausalContext {
	cause := hookwire.CausalContext{RootID: channel.ClientMsgID(id, m.ID), Trust: hookwire.TrustExternalUntrusted}
	if m.Owner != nil && *m.Owner {
		cause.Trust = hookwire.TrustOwner
	}
	return cause
}

// outgoing is a message on its way out. Its send tried again after an interruption goes with the text the rules let it
// go with the first time: they see it once, and its parts stay the same.
type outgoing struct{ channel, ref, text string }

// passedMost bounds the messages remembered between an interrupted send and its next try.
const passedMost = 64

// judgeSend is judge for a message going out.
func (d *Domain) judgeSend(ctx context.Context, view channel.View, kind string, out outgoing) (string, error) {
	d.passedMu.Lock()
	text, ok := d.passed[out]
	d.passedMu.Unlock()
	if ok {
		return text, nil
	}
	text, err := d.judge(ctx, hookwire.ChannelSend, hookwire.SessionContext{}, hookwire.CausalContext{},
		hookwire.ChannelPayload{ChannelID: out.channel, ChannelKind: string(view.Kind), Kind: kind, Text: out.text})
	if err != nil {
		return "", err
	}
	d.passedMu.Lock()
	defer d.passedMu.Unlock()
	if d.passed == nil || len(d.passed) >= passedMost {
		d.passed = map[outgoing]string{}
	}
	d.passed[out] = text
	return text, nil
}

// wentOut forgets a message that went out whole.
func (d *Domain) wentOut(out outgoing) {
	d.passedMu.Lock()
	defer d.passedMu.Unlock()
	delete(d.passed, out)
}
