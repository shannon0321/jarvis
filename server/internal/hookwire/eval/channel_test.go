package eval

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

func channelRule(id, event, match, handler string) string {
	return `{"id":"` + id + `","event":"` + event + `","match":` + match + `,"handler":` + handler + `}`
}

const (
	denies     = `{"type":"declarative","action":"deny"}`
	runsAFile  = `{"type":"command","command":["check"]}`
	runsToOpen = `{"type":"command","command":["check"],"failure_policy":"fail_open"}`
)

// A rule of a channel event is taken by channel_ids, channel_kinds, text_regex and any, and a declarative one passes or
// denies: it has no card to ask with and no turn to add to. The channel keys are no other event's.
func TestChannelRulesSayOnlyWhatAChannelEventCan(t *testing.T) {
	t.Parallel()
	all := `{}`
	taken := map[string]string{
		"a deny":            channelRule("a", "ChannelSend", all, denies),
		"a pass":            channelRule("a", "ChannelReceived", `{"channel_kinds":["mention"]}`, `{"type":"declarative","action":"pass"}`),
		"every channel key": channelRule("a", "ChannelSend", `{"channel_ids":["c"],"channel_kinds":["im"],"text_regex":"x","any":[{"channel_ids":["d"]}]}`, denies),
		"a command":         channelRule("a", "ChannelSend", all, runsAFile),
		"an observer":       `{"id":"a","event":"ChannelReceived","mode":"observe","handler":` + runsAFile + `}`,
		"a webhook":         channelRule("a", "ChannelReceived", all, `{"type":"http","url":"https://example.com/h","failure_policy":"ask_owner"}`),
		"an extension":      channelRule("a", "ChannelSend", all, `{"type":"extension","extension_id":"e"}`),
	}
	for name, raw := range taken {
		if _, err := CheckRule(json.RawMessage(raw)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, _, err := DecodeRule(json.RawMessage(raw)); err != nil {
			t.Errorf("%s from a file: %v", name, err)
		}
	}
	refused := map[string]string{
		"a declarative rewrite": channelRule("a", "ChannelSend", all, `{"type":"declarative","action":"transform_payload","transform_payload":{"text":"x"}}`),
		"a question":            channelRule("a", "ChannelSend", all, `{"type":"declarative","action":"ask_owner"}`),
		"a supervisor's word":   channelRule("a", "ChannelReceived", all, `{"type":"declarative","action":"ask_supervisor"}`),
		"a turn to keep":        channelRule("a", "ChannelSend", all, `{"type":"declarative","action":"continue_turn"}`),
		"added context":         channelRule("a", "ChannelReceived", all, `{"type":"declarative","action":"inject_context","inject_context":[{"text":"x"}]}`),
		"context beside a deny": channelRule("a", "ChannelReceived", all, `{"type":"declarative","action":"deny","inject_context":[{"text":"x"}]}`),
		"an empty channel list": channelRule("a", "ChannelSend", `{"channel_ids":[]}`, denies),
		"channels of a tool":    channelRule("a", "PreToolCall", `{"channel_ids":["c"]}`, denies),
		"channels of an item":   inboxRule("a", `{"sources":["github"],"channel_ids":["c"]}`, filing(`{"archive":true}`)),
		"channels in a branch":  channelRule("a", "TaskPlanned", `{"any":[{"channel_ids":["c"]}]}`, denies),
		"an agent to wake":      channelRule("a", "ChannelSend", all, `{"type":"agent","target":{"kind":"main"}}`),
		"a batch":               `{"id":"a","event":"ChannelReceived","mode":"observe","coalesce":{"by":"rule","window_ms":1000},"handler":` + runsAFile + `}`,
		"a quota of its own":    `{"id":"a","event":"ChannelSend","limits":{"max_runs_per_hour":1},"handler":` + denies + `}`,
	}
	for _, key := range []string{`"roles":["main"]`, `"harnesses":["claude"]`, `"tool_names":["Bash"]`, `"tool_kinds":["execute"]`,
		`"command_regex":"x"`, `"cwd_globs":["/x"]`, `"path_globs":["/x"]`, `"signal_kinds":["k"]`, `"sources":["github"]`,
		`"adapter_ids":["a"]`, `"conversations":["c"]`, `"senders":["s"]`, `"addressed_to":["owner"]`, `"kinds":["answer"]`,
		`"title_regex":"x"`, `"any":[{"tool_names":["Bash"]}]`} {
		refused["a key a message has nothing for: "+key] = channelRule("a", "ChannelSend", `{`+key+`}`, denies)
	}
	for name, raw := range refused {
		if _, err := CheckRule(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: CheckRule took %s", name, raw)
		}
		dir := t.TempDir()
		write(t, dir, `{"version":1,"hooks":[`+raw+`]}`)
		if got := compiled(Dependencies{ConfigDir: dir, Logf: t.Logf}).Snapshot(); len(got) != 0 && name != "an empty channel list" {
			t.Errorf("%s: the files' path took %s", name, raw) // only the store refuses an empty list, as elsewhere
		}
	}
	_, err := CheckRule(json.RawMessage(channelRule("a", "ChannelSend", `{"roles":["main"]}`, denies)))
	if err == nil || !strings.Contains(err.Error(), "match.roles is not a key of ChannelSend, whose keys are channel_ids, channel_kinds, text_regex and any") {
		t.Fatalf("the refusal does not name what works: %v", err)
	}
}

// judge puts a channel message to the engine as its host does: a rewrite is the same payload with another text.
func judge(t *testing.T, e *Engine, event hookwire.Event, p hookwire.ChannelPayload) (Result, hookwire.ChannelPayload) {
	t.Helper()
	raw, _ := json.Marshal(p)
	got, err := e.Run(t.Context(), hookwire.Invocation{Plane: hookwire.Manager, Event: event, Payload: raw}, func(next json.RawMessage) bool {
		_, ok := hookwire.ChannelTransform(p, next)
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TransformPayload != nil {
		if err := json.Unmarshal(got.TransformPayload, &p); err != nil {
			t.Fatal(err)
		}
	}
	return got, p
}

func rulesEngine(t *testing.T, d Dependencies, rules ...string) *Engine {
	t.Helper()
	d.ConfigDir, d.Logf = t.TempDir(), t.Logf
	write(t, d.ConfigDir, `{"version":1,"hooks":[`+strings.Join(rules, ",")+`]}`)
	return compiled(d)
}

// A channel rule takes a message by its channel, its kind of channel and its text, and no other.
func TestChannelRulesMatchTheMessage(t *testing.T) {
	t.Parallel()
	e := rulesEngine(t, Dependencies{},
		channelRule("one", "ChannelSend", `{"channel_ids":["c1"],"text_regex":"budget"}`, denies),
		channelRule("public", "ChannelSend", `{"channel_kinds":["mention"]}`, denies),
		channelRule("in", "ChannelReceived", `{"text_regex":"shutdown"}`, denies))
	for _, tc := range []struct {
		event              hookwire.Event
		channel, kind, say string
		by                 string
	}{
		{hookwire.ChannelSend, "c1", "im", "the budget", "one"},
		{hookwire.ChannelSend, "c1", "im", "the plan", ""},
		{hookwire.ChannelSend, "c2", "im", "the budget", ""},
		{hookwire.ChannelSend, "c2", "mention", "the plan", "public"},
		{hookwire.ChannelReceived, "c1", "im", "the budget", ""},
		{hookwire.ChannelReceived, "c1", "mention", "shutdown now", "in"},
	} {
		got, _ := judge(t, e, tc.event, hookwire.ChannelPayload{ChannelID: tc.channel, ChannelKind: tc.kind, Text: tc.say})
		if want := map[bool]hookwire.Action{true: hookwire.Deny, false: hookwire.Pass}[tc.by != ""]; got.Action != want || got.RuleID != tc.by {
			t.Errorf("%s %s %s %q: %s by %q, want %s by %q", tc.event, tc.channel, tc.kind, tc.say, got.Action, got.RuleID, want, tc.by)
		}
	}
}

// A handler may rewrite the text and nothing else. What it cannot decide refuses the message, unless its rule opens.
func TestAChannelHandlerRewritesTheTextAlone(t *testing.T) {
	t.Parallel()
	message := hookwire.ChannelPayload{ChannelID: "c1", ChannelKind: "im", Kind: "answer", Text: "the draft"}
	rewritten := message
	rewritten.Text = "the final"
	moved := rewritten
	moved.ChannelID = "c2"
	says := func(action hookwire.Action, p *hookwire.ChannelPayload) string {
		d := hookwire.Decision{Action: action}
		if p != nil {
			d.TransformPayload, _ = json.Marshal(*p)
		}
		raw, _ := json.Marshal(d)
		return string(raw)
	}
	for _, tc := range []struct {
		name, out string
		exit      int
		open      bool
		want      hookwire.Action
		text      string
	}{
		{name: "a rewrite", out: says(hookwire.TransformPayload, &rewritten), want: hookwire.TransformPayload, text: "the final"},
		{name: "nothing said", want: hookwire.Pass, text: "the draft"},
		{name: "exit 2", exit: 2, want: hookwire.Deny, text: "the draft"},
		{name: "another channel", out: says(hookwire.TransformPayload, &moved), want: hookwire.Deny, text: "the draft"},
		{name: "a question", out: says(hookwire.AskOwner, nil), want: hookwire.Deny, text: "the draft"},
		{name: "added context", out: says(hookwire.InjectContext, nil), want: hookwire.Deny, text: "the draft"},
		{name: "a crash", exit: 1, want: hookwire.Deny, text: "the draft"},
		{name: "a crash of an open rule", exit: 1, open: true, want: hookwire.Pass, text: "the draft"},
	} {
		runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
			return CommandResult{ExitCode: tc.exit, Stdout: []byte(tc.out)}, nil
		}}
		handler := runsAFile
		if tc.open {
			handler = runsToOpen
		}
		e := rulesEngine(t, Dependencies{Commands: runner}, channelRule("a", "ChannelSend", `{}`, handler))
		got, p := judge(t, e, hookwire.ChannelSend, message)
		if got.Action != tc.want || p.Text != tc.text || runner.count() != 1 {
			t.Errorf("%s: %s %q after %d runs, want %s %q", tc.name, got.Action, p.Text, runner.count(), tc.want, tc.text)
		}
	}
}

// Each rewrite is judged by the rules after it, which still know the channel.
func TestARewriteGoesOnToTheNextChannelRule(t *testing.T) {
	t.Parallel()
	rewrite := func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		return CommandResult{Stdout: []byte(`{"action":"transform_payload","transform_payload":{"channel_id":"c1","channel_kind":"im","text":"now secret"}}`)}, nil
	}
	e := rulesEngine(t, Dependencies{Commands: &commands{answer: rewrite}},
		`{"id":"first","event":"ChannelSend","priority":1,"handler":`+runsAFile+`}`,
		`{"id":"second","event":"ChannelSend","priority":2,"match":{"channel_ids":["c1"],"text_regex":"secret"},"handler":`+denies+`}`)
	got, _ := judge(t, e, hookwire.ChannelSend, hookwire.ChannelPayload{ChannelID: "c1", ChannelKind: "im", Text: "harmless"})
	if got.Action != hookwire.Deny || got.RuleID != "second" {
		t.Fatalf("the rewritten text was not judged: %s by %q", got.Action, got.RuleID)
	}
}

// An observer sees what goes through, and decides nothing.
func TestAChannelObserverDecidesNothing(t *testing.T) {
	t.Parallel()
	seen := make(chan hookwire.ChannelPayload, 1)
	runner := &commands{answer: func(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
		var p hookwire.ChannelPayload
		_ = json.Unmarshal(in.Payload, &p)
		seen <- p
		return CommandResult{ExitCode: 2}, nil
	}}
	e := rulesEngine(t, Dependencies{Commands: runner},
		`{"id":"watch","event":"ChannelReceived","mode":"observe","handler":`+runsAFile+`}`)
	if got, _ := judge(t, e, hookwire.ChannelReceived, hookwire.ChannelPayload{ChannelID: "c1", ChannelKind: "im", Text: "hi"}); got.Action != hookwire.Pass {
		t.Fatalf("an observer decided %s", got.Action)
	}
	e.watch.busy.Wait()
	if p := <-seen; p.Text != "hi" || p.ChannelID != "c1" || !slices.Equal(runner.runs, []string{"check"}) {
		t.Fatalf("the observer saw %+v after %v", p, runner.runs)
	}
}
