package channels

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// noHooks is an owner with no hooks.
type noHooks struct{}

func (noHooks) Judge(context.Context, hookwire.Invocation, func(json.RawMessage) bool) (hookwire.Decision, string, error) {
	return hookwire.Decision{Action: hookwire.Pass}, "", nil
}

// judged answers as decide says and keeps what was put to it.
type judged struct {
	asked  []hookwire.Invocation
	decide func(hookwire.ChannelPayload) hookwire.Decision
	err    error
}

func (j *judged) Judge(_ context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (hookwire.Decision, string, error) {
	j.asked = append(j.asked, in)
	if j.err != nil || j.decide == nil {
		return hookwire.Decision{Action: hookwire.Pass}, "", j.err
	}
	d := j.decide(j.payload(len(j.asked) - 1))
	if d.TransformPayload != nil && !valid(d.TransformPayload) {
		return hookwire.Decision{Action: hookwire.Deny, Reason: "rule"}, "rule", nil // what the engine does with it
	}
	return d, "rule", nil
}

func (j *judged) payload(i int) hookwire.ChannelPayload {
	var p hookwire.ChannelPayload
	_ = json.Unmarshal(j.asked[i].Payload, &p)
	return p
}

// rewrites is a decision that gives p another text.
func rewrites(p hookwire.ChannelPayload, text string) hookwire.Decision {
	p.Text = text
	raw, _ := json.Marshal(p)
	return hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: raw}
}

type english struct{}

func (english) Language(context.Context) i18n.Lang { return i18n.En }
func (english) CurrentBinding(string, uint64) bool { return true }
func (english) RunCommand(context.Context, string, channel.Message, string, uint64) (bool, string) {
	return false, ""
}
func (english) Tell(context.Context, string, string, string, string) error { return nil }
func (english) Logf(string, ...any)                                        {}

func sending(out *multipartDelivery, hooks Hooks) *Domain {
	return New(Dependencies{Outbound: out, Hooks: hooks, Incoming: english{}})
}

const long = "First part of the answer\nSecond part of the answer\nThird part of the answer"

func answer(text string) channel.SendParams {
	return channel.SendParams{Ref: "delivery", Text: text, Kind: channel.OutAnswer}
}

func texts(out *multipartDelivery) []string {
	var all []string
	for _, p := range out.parts {
		all = append(all, p.message.Text)
	}
	return all
}

// A message is judged whole, before it is split, and once however many parts it takes.
func TestASendIsJudgedOnceBeforeItIsSplit(t *testing.T) {
	t.Parallel()
	out, hooks := &multipartDelivery{}, &judged{}
	if err := sending(out, hooks).Send(t.Context(), "example", answer(long)); err != nil {
		t.Fatal(err)
	}
	if len(hooks.asked) != 1 || len(out.parts) != 3 {
		t.Fatalf("%d judgments for %d parts", len(hooks.asked), len(out.parts))
	}
	want := hookwire.ChannelPayload{ChannelID: "example", Kind: channel.OutAnswer, Text: long}
	if in, p := hooks.asked[0], hooks.payload(0); in.Event != hookwire.ChannelSend || p != want || in.Causal != (hookwire.CausalContext{}) {
		t.Fatalf("judged %s %+v, causal %+v", in.Event, p, in.Causal)
	}
}

// A send tried again after an interruption goes with what the rules let it go with, unasked: its parts stay the ones the
// chat app already has. Once all of it is out, the next message is judged anew.
func TestAnInterruptedSendIsJudgedOnce(t *testing.T) {
	t.Parallel()
	out := &multipartDelivery{failAfter: 2, interruption: errors.New("send interrupted")}
	answers := 0
	hooks := &judged{decide: func(p hookwire.ChannelPayload) hookwire.Decision {
		answers++
		return rewrites(p, strings.ToUpper(p.Text)) // a handler need not answer the same twice
	}}
	d := sending(out, hooks)
	if err := d.Send(t.Context(), "example", answer(long)); !errors.Is(err, out.interruption) {
		t.Fatalf("interrupted: %v", err)
	}
	first := texts(out)
	out.parts, out.failAfter = nil, 0
	if err := d.Send(t.Context(), "example", answer(long)); err != nil {
		t.Fatal(err)
	}
	if again := texts(out); answers != 1 || len(again) != 3 || !slices.Equal(first, again[:2]) || !strings.HasPrefix(again[2], "THIRD") {
		t.Fatalf("%d judgments; %q then %q", answers, first, again)
	}
	if err := d.Send(t.Context(), "example", answer(long)); err != nil || answers != 2 {
		t.Fatalf("the next send: %v after %d judgments", err, answers)
	}
}

// A refused message sends nothing, says which rule refused it, and is no send to try again.
func TestARefusedMessageSendsNothing(t *testing.T) {
	t.Parallel()
	for _, action := range []hookwire.Action{hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor} {
		out := &multipartDelivery{}
		hooks := &judged{decide: func(hookwire.ChannelPayload) hookwire.Decision {
			return hookwire.Decision{Action: action, Reason: "not out of hours"}
		}}
		err := sending(out, hooks).Send(t.Context(), "example", answer(long))
		if !errors.Is(err, ErrRefused) || err.Error() != "your hook rule refused it: not out of hours" || len(out.parts) != 0 {
			t.Errorf("%s: %v after %d parts", action, err, len(out.parts))
		}
	}
	quiet := &judged{decide: func(hookwire.ChannelPayload) hookwire.Decision {
		return hookwire.Decision{Action: hookwire.Deny, Reason: "rule"} // no words of its own
	}}
	if err := sending(&multipartDelivery{}, quiet).Send(t.Context(), "example", answer(long)); err == nil || err.Error() != "your hook rule refused it" {
		t.Fatalf("%v", err)
	}
}

// Rules that cannot be read stop the message, and the send is one to try again.
func TestUnreadRulesStopASend(t *testing.T) {
	t.Parallel()
	out, broken := &multipartDelivery{}, errors.New("the stored hooks could not be read")
	err := sending(out, &judged{err: broken}).Send(t.Context(), "example", answer(long))
	if !errors.Is(err, broken) || errors.Is(err, ErrRefused) || len(out.parts) != 0 {
		t.Fatalf("%v after %d parts", err, len(out.parts))
	}
}

// Pictures are those of the text as the rules leave it.
func TestARewriteIsWhatGoesOut(t *testing.T) {
	t.Parallel()
	out := &multipartDelivery{image: channel.Blob{Name: "picture", MIME: "image/png", Data: []byte("image data")}}
	hooks := &judged{decide: func(p hookwire.ChannelPayload) hookwire.Decision { return rewrites(p, "brief\npicture") }}
	if err := sending(out, hooks).Send(t.Context(), "example", answer(long)); err != nil {
		t.Fatal(err)
	}
	if len(out.parts) != 1 || out.parts[0].message.Text != "brief" || len(out.parts[0].images) != 1 {
		t.Fatalf("%+v", out.parts)
	}
}

// A rule sees a message with its secrets left out; unless it rewrites the message, what goes out is as it was.
func TestRulesNeverSeeASecret(t *testing.T) {
	t.Parallel()
	const secret = "sk-test0123456789abcdef"
	text := "key " + secret
	for name, tc := range map[string]struct {
		decide func(hookwire.ChannelPayload) hookwire.Decision
		sent   string
	}{
		"passed":            {nil, text},
		"the text returned": {func(p hookwire.ChannelPayload) hookwire.Decision { return rewrites(p, p.Text) }, text},
		"rewritten":         {func(p hookwire.ChannelPayload) hookwire.Decision { return rewrites(p, "re: "+p.Text) }, "re: key [redacted]"},
	} {
		out, hooks := &multipartDelivery{}, &judged{decide: tc.decide}
		if err := sending(out, hooks).Send(t.Context(), "example", answer(text)); err != nil {
			t.Fatal(err)
		}
		if seen := string(hooks.asked[0].Payload); strings.Contains(seen, secret) || !strings.Contains(seen, "[redacted]") {
			t.Errorf("%s: the rules saw %s", name, seen)
		}
		if got := texts(out); !slices.Equal(got, []string{tc.sent}) {
			t.Errorf("%s: sent %q, want %q", name, got, tc.sent)
		}
	}
}
