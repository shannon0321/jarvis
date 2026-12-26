package assistant

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// channelCommand answers the command hooks of a channel test and keeps what each was given.
type channelCommand struct {
	mu     sync.Mutex
	asked  []hookwire.Invocation
	answer func(hookwire.Invocation) eval.CommandResult
}

func (c *channelCommand) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, in)
	if c.answer == nil {
		return eval.CommandResult{}, nil
	}
	return c.answer(in), nil
}

func (c *channelCommand) invocations() []hookwire.Invocation {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]hookwire.Invocation(nil), c.asked...)
}

// withChannelHooks gives s a hooks file of the owner's holding rules.
func withChannelHooks(t *testing.T, s *Service, commands *channelCommand, rules ...string) {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "channels.json"), []byte(`{"version":1,"hooks":[`+strings.Join(rules, ",")+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Logf: t.Logf, Commands: commands, Store: s.hookRules, Tripped: s.hookRules.Trip})
}

func channelCommandRule(id, event string) string {
	return `{"id":"` + id + `","event":"` + event + `","handler":{"type":"command","command":["check"]}}`
}

// chatGot is what the chat app was sent, as "<kind>: <text>".
func chatGot(sent []map[string]any) []string {
	out := []string{}
	for _, m := range sent {
		out = append(out, m["kind"].(string)+": "+m["text"].(string))
	}
	return out
}

// A rule of the owner's refuses a message of theirs before anything of it reaches a conversation, and the chat is told
// which rule and why. Another message goes on as ever.
func TestAChannelRuleRefusesAMessageBeforeItReachesAConversation(t *testing.T) {
	t.Parallel()
	s, f, sent := channelServiceForKind(t, channel.KindIM)
	withChannelHooks(t, s, &channelCommand{},
		`{"id":"no-deploys","event":"ChannelReceived","match":{"text_regex":"deploy"},"handler":{"type":"declarative","action":"deny","reason":"not from a chat"}}`)
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "deploy it now"}, "")

	lang := s.botLang(t.Context())
	refused := i18n.T(lang, "assistant-channels_plugin.hook_refused_why", i18n.Args{"rule": i18n.Verbatim("no-deploys"), "reason": i18n.Verbatim("not from a chat")})
	note := "note: " + i18n.T(lang, "assistant-channels_plugin.not_sent", i18n.Args{"error": i18n.Verbatim(refused)})
	if got := chatGot(*sent); len(got) != 1 || got[0] != note || (*sent)[0]["reply_to"] != "m1" {
		t.Fatalf("the chat got %q, want %q", got, note)
	}
	if len(f.sentOnce) != 0 || len(s.channelRuns("")) != 0 {
		t.Fatalf("a refused message reached a conversation: %+v, runs %+v", f.sentOnce, s.channelRuns(""))
	}
	s.channelReceive("examplechat", channel.Message{ID: "m2", Text: "what changed?"}, "")
	if len(f.sentOnce) != 1 || len(s.channelRuns("")) != 1 {
		t.Fatalf("a message no rule refuses: %d sends", len(f.sentOnce))
	}
}

// What a handler rewrites is what the conversation is told.
func TestAChannelRuleRewritesWhatReachesTheConversation(t *testing.T) {
	t.Parallel()
	s, f, _ := channelServiceForKind(t, channel.KindIM)
	commands := &channelCommand{answer: func(in hookwire.Invocation) eval.CommandResult {
		var p hookwire.ChannelPayload
		_ = json.Unmarshal(in.Payload, &p)
		p.Text = strings.ReplaceAll(p.Text, "production", "staging")
		raw, _ := json.Marshal(p)
		out, _ := json.Marshal(hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: raw})
		return eval.CommandResult{Stdout: out}
	}}
	withChannelHooks(t, s, commands, channelCommandRule("safer", "ChannelReceived"))
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "restart production"}, "")
	if len(f.sentOnce) != 1 {
		t.Fatalf("%d sends", len(f.sentOnce))
	}
	if text := f.sentOnce[0]["text"].(string); !strings.Contains(text, "restart staging") || strings.Contains(text, "restart production") {
		t.Fatalf("the conversation was told %q", text)
	}
}

// A rule sees where a message is from and where it goes: the owner's own request when the channel attests it, outside
// content when it does not say.
func TestAChannelRuleSeesWhereAMessageIsFrom(t *testing.T) {
	t.Parallel()
	s, _, _ := channelServiceForKind(t, channel.KindIM)
	commands := &channelCommand{}
	withChannelHooks(t, s, commands, channelCommandRule("watch", "ChannelReceived"))
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "hello", Images: []channel.Blob{{MIME: "image/png", Data: []byte("x")}}}, "")
	s.channelReceive("examplechat", channel.Message{ID: "m2", Text: "hello", Owner: new(true)}, "")
	asked := commands.invocations()
	if len(asked) != 2 {
		t.Fatalf("asked %d times", len(asked))
	}
	for i, want := range []hookwire.CausalContext{
		{RootID: "examplechat-m1", Trust: hookwire.TrustExternalUntrusted},
		{RootID: "examplechat-m2", Trust: hookwire.TrustOwner},
	} {
		in := asked[i]
		if in.Causal != want || in.Plane != hookwire.Manager || in.Session.MachineID != "server" || in.Session.SessionID != "m1" {
			t.Errorf("message %d: %+v %+v on %s", i+1, in.Causal, in.Session, in.Plane)
		}
	}
	var p hookwire.ChannelPayload
	_ = json.Unmarshal(asked[0].Payload, &p)
	if (p != hookwire.ChannelPayload{ChannelID: "examplechat", ChannelKind: "im", Text: "hello", Attachments: 1}) {
		t.Errorf("payload %+v", p)
	}
}

// Commands and answers to what was asked are the owner steering, not messages to judge.
func TestChannelCommandsAndAnswersAreNotJudged(t *testing.T) {
	t.Parallel()
	s, f, notes, resolves := newTextAskService(t, proto.Interaction{ID: "ix_q", Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "Which city?"}}})
	withChannelHooks(t, s, &channelCommand{}, `{"id":"closed","event":"ChannelReceived","handler":{"type":"declarative","action":"deny"}}`)
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "Beijing"}, "")
	if len(*resolves) != 1 {
		t.Fatalf("the answer did not go through: %+v", *resolves)
	}
	*notes = nil
	s.channelReceive("examplechat", channel.Message{ID: "m2", Text: "/help"}, "")
	if got := chatGot(*notes); len(got) != 1 || got[0] != "note: "+i18n.T(s.botLang(t.Context()), "assistant-channels_plugin.help") {
		t.Fatalf("/help: %q", got)
	}
	if len(f.sentOnce) != 0 {
		t.Fatalf("%+v", f.sentOnce)
	}
}

// A refusal is told once: the note is itself a message to the chat, and when a rule refuses it too nothing follows.
func TestChannelRefusalsDoNotLoop(t *testing.T) {
	t.Parallel()
	s, f, sent := channelServiceForKind(t, channel.KindIM)
	deny := &channelCommand{answer: func(hookwire.Invocation) eval.CommandResult { return eval.CommandResult{ExitCode: 2} }}
	withChannelHooks(t, s, deny, channelCommandRule("in", "ChannelReceived"), channelCommandRule("out", "ChannelSend"))
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "hello"}, "")
	var events []hookwire.Event
	for _, in := range deny.invocations() {
		events = append(events, in.Event)
	}
	if len(events) != 2 || events[0] != hookwire.ChannelReceived || events[1] != hookwire.ChannelSend {
		t.Fatalf("rules ran for %v", events)
	}
	if len(*sent) != 0 || len(f.sentOnce) != 0 {
		t.Fatalf("sent %q, into the conversation %+v", chatGot(*sent), f.sentOnce)
	}
}

// A refused answer ends its run: it is not tried again, the chat is told once where to find it, and a rule that refuses
// that line as well ends it there.
func TestARefusedChannelAnswerIsSaidOnce(t *testing.T) {
	t.Parallel()
	for name, rule := range map[string]string{
		"the answer":   `{"id":"private","event":"ChannelSend","match":{"text_regex":"salary"},"handler":{"type":"declarative","action":"deny"}}`,
		"all it sends": `{"id":"private","event":"ChannelSend","handler":{"type":"declarative","action":"deny"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, sent := channelServiceForKind(t, channel.KindIM)
			withChannelHooks(t, s, &channelCommand{}, rule)
			r := &channel.Run{ID: "examplechat_m1", Channel: "examplechat", ReplyTo: "m1", Base: 3}
			if err := (extensionSink{s: s, id: "examplechat"}).answer(t.Context(), r, "the salary table", "", 0, true, false, channel.EndDone); err != nil {
				t.Fatalf("the run would try again: %v", err)
			}
			lang := s.botLang(t.Context())
			refused := i18n.T(lang, "assistant-channels_plugin.hook_refused", i18n.Args{"rule": i18n.Verbatim("private")})
			want := []string{"note: " + i18n.T(lang, "assistant-channels_plugin.answer_refused", i18n.Args{"error": i18n.Verbatim(refused)})}
			if name == "all it sends" {
				want = []string{}
			}
			if got := chatGot(*sent); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("the chat got %q, want %q", got, want)
			}
		})
	}
}

// The owner's pause of every hook lets channel messages through, as it does everything else.
func TestPausedHooksDoNotJudgeChannels(t *testing.T) {
	t.Parallel()
	s, f, _ := channelServiceForKind(t, channel.KindIM)
	withChannelHooks(t, s, &channelCommand{}, `{"id":"closed","event":"ChannelReceived","handler":{"type":"declarative","action":"deny"}}`)
	s.pauses.mu.Lock()
	s.pauses.read, s.pauses.revision, s.pauses.all = true, s.hookRules.Revision(), true
	s.pauses.mu.Unlock()
	s.channelReceive("examplechat", channel.Message{ID: "m1", Text: "hello"}, "")
	if len(f.sentOnce) != 1 {
		t.Fatalf("%d sends while every hook is paused", len(f.sentOnce))
	}
}
