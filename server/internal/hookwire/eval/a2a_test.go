package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

const (
	refuses      = `{"type":"declarative","action":"deny"}`
	checks       = `{"type":"command","command":["check"]}`
	checksOpenly = `{"type":"command","command":["check"],"failure_policy":"fail_open"}`
	external     = `{"peer_kinds":["external"]}`
)

func a2aRule(event, mode, match, handler string) string {
	return fmt.Sprintf(`{"id":"a","event":%q,"mode":%q,"match":%s,"handler":%s}`, event, mode, match, handler)
}

// A rule of an exchange between Agents is taken by the exchange's keys and the session's. A gate of an arrival names the
// external peers, a declarative rule changes nothing, and the peer keys are no other event's.
func TestA2ARulesSayOnlyWhatAnExchangeCan(t *testing.T) {
	t.Parallel()
	every := `{"peer_kinds":["internal","external"],"peer_ids":["p"],"intents":["custom"],"text_regex":"x",` +
		`"roles":["main"],"harnesses":["claude"],"cwd_globs":["/x/**"],"any":[{"peer_ids":["q"]}]}`
	taken := map[string]string{
		"a deny":                  a2aRule("A2ASend", "", `{}`, refuses),
		"a question":              a2aRule("A2ASend", "", every, `{"type":"declarative","action":"ask_owner"}`),
		"a supervisor's word":     a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"ask_supervisor"}`),
		"a command":               a2aRule("A2ASend", "", every, checks),
		"a webhook":               a2aRule("A2ASend", "", `{}`, `{"type":"http","url":"https://example.com/h"}`),
		"an extension":            a2aRule("A2ASend", "gate", `{}`, `{"type":"extension","extension_id":"e"}`),
		"a send's observer":       a2aRule("A2ASend", "observe", `{}`, checks),
		"every arrival, observed": a2aRule("A2AReceived", "observe", `{}`, checks),
		"an internal arrival":     a2aRule("A2AReceived", "observe", `{"peer_kinds":["internal"]}`, checks),
		"an external deny":        a2aRule("A2AReceived", "", external, refuses),
		"an external command":     a2aRule("A2AReceived", "gate", external, checks),
		"external in branches": a2aRule("A2AReceived", "", `{"any":[{"peer_kinds":["external"],"peer_ids":["p"]},`+
			`{"peer_kinds":["external"],"text_regex":"x"}]}`, refuses),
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
		"a gate of every arrival":        a2aRule("A2AReceived", "", `{}`, refuses),
		"a gate of internal arrivals":    a2aRule("A2AReceived", "", `{"peer_kinds":["internal"]}`, refuses),
		"a gate of both arrivals":        a2aRule("A2AReceived", "gate", `{"peer_kinds":["external","internal"]}`, checks),
		"a gate with one internal way":   a2aRule("A2AReceived", "", `{"any":[{"peer_kinds":["external"]},{"peer_ids":["p"]}]}`, refuses),
		"an extension's gate of all":     a2aRule("A2AReceived", "", `{}`, `{"type":"extension","extension_id":"e"}`),
		"a question about an arrival":    a2aRule("A2AReceived", "", external, `{"type":"declarative","action":"ask_owner"}`),
		"a rewrite without a handler":    a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"transform_payload","transform_payload":{"text":"x"}}`),
		"added context":                  a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"inject_context","inject_context":[{"text":"x"}]}`),
		"context beside a deny":          a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"deny","inject_context":[{"text":"x"}]}`),
		"a message beside a deny":        a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"deny","emit_messages":[{"summary":"x"}]}`),
		"no action":                      a2aRule("A2ASend", "", `{}`, `{"type":"declarative"}`),
		"a turn to keep":                 a2aRule("A2ASend", "", `{}`, `{"type":"declarative","action":"continue_turn"}`),
		"an Inbox agent":                 a2aRule("A2ASend", "", `{}`, `{"type":"agent","target":{"kind":"main"}}`),
		"a batch":                        `{"id":"a","event":"A2ASend","coalesce":{"by":"rule","window_ms":1000},"handler":` + refuses + `}`,
		"an unknown kind of peer":        a2aRule("A2ASend", "", `{"peer_kinds":["partner"]}`, refuses),
		"an unknown kind in a branch":    a2aRule("A2ASend", "", `{"any":[{"peer_kinds":["partner"]}]}`, refuses),
		"peers of a tool call":           a2aRule("PreToolCall", "", `{"peer_ids":["p"]}`, refuses),
		"peers of a computer's event":    a2aRule("SessionStart", "", external, refuses),
		"peers of a plan":                a2aRule("TaskPlanned", "", `{"any":[{"intents":["custom"]}]}`, refuses),
		"peers of an Inbox item":         inboxRule("a", `{"sources":["github"],"peer_kinds":["internal"]}`, filing(`{"archive":true}`)),
		"text of a tool call":            a2aRule("PreToolCall", "", `{"text_regex":"x"}`, refuses),
		"peers of a chat message":        a2aRule("ChannelSend", "", `{"peer_ids":["p"]}`, refuses),
		"channels of an exchange":        a2aRule("A2ASend", "", `{"channel_ids":["c"]}`, refuses),
		"an empty list of peers":         a2aRule("A2ASend", "", `{"peer_ids":[]}`, refuses),
		"an empty list of kinds":         a2aRule("A2ASend", "", `{"peer_kinds":[]}`, refuses),
		"an empty list of intents":       a2aRule("A2ASend", "", `{"intents":[]}`, refuses),
		"an empty list of kinds to gate": a2aRule("A2AReceived", "", `{"peer_kinds":[]}`, refuses),
	}
	for _, key := range []string{`"tool_names":["Bash"]`, `"tool_kinds":["execute"]`, `"command_regex":"x"`, `"path_globs":["/x"]`,
		`"signal_kinds":["k"]`, `"sources":["github"]`, `"adapter_ids":["a"]`, `"channel_kinds":["im_dm"]`, `"conversations":["c"]`,
		`"senders":["s"]`, `"addressed_to":["owner"]`, `"kinds":["push"]`, `"title_regex":"x"`, `"any":[{"tool_names":["Bash"]}]`} {
		refused["a key an exchange has nothing for: "+key] = a2aRule("A2ASend", "", `{`+key+`}`, refuses)
	}
	for name, raw := range refused {
		if _, err := CheckRule(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: CheckRule took %s", name, raw)
		}
		dir := t.TempDir()
		hooksFile(t, dir, raw)
		// Only the store refuses an empty list, as elsewhere; a gate of arrivals still needs its peers named.
		if got := compiled(Dependencies{ConfigDir: dir, Logf: t.Logf}).Snapshot(); len(got) != 0 &&
			!strings.HasPrefix(name, "an empty list of") || name == "an empty list of kinds to gate" && len(got) != 0 {
			t.Errorf("%s: the files' path took %s", name, raw)
		}
	}
	_, err := CheckRule(json.RawMessage(a2aRule("A2ASend", "", `{"tool_names":["Bash"]}`, refuses)))
	if err == nil || !strings.Contains(err.Error(), "match.tool_names is not a key of A2ASend, whose keys are peer_kinds, peer_ids") {
		t.Fatalf("the refusal does not name what works: %v", err)
	}
}

// exchange is an invocation of event about p, in a conversation of claude's.
func exchange(event hookwire.Event, p hookwire.A2APayload) hookwire.Invocation {
	raw, _ := json.Marshal(p)
	return hookwire.Invocation{Plane: hookwire.Manager, Event: event, Payload: raw,
		Session: hookwire.SessionContext{SessionID: "s", Role: "worker", Harness: "claude", Cwd: "/x/repo"}}
}

func a2aEngine(t *testing.T, d Dependencies, rules ...string) *Engine {
	t.Helper()
	d.ConfigDir, d.Logf = t.TempDir(), t.Logf
	hooksFile(t, d.ConfigDir, strings.Join(rules, ","))
	return compiled(d)
}

// A rule takes an exchange by whom it is with, what it is for, what it says and what goes with it, and no other.
func TestA2ARulesMatchTheExchange(t *testing.T) {
	t.Parallel()
	rule := func(id, event, match string) string {
		return fmt.Sprintf(`{"id":%q,"event":%q,"match":%s,"handler":%s}`, id, event, match, refuses)
	}
	e := a2aEngine(t, Dependencies{},
		rule("peer", "A2ASend", `{"peer_ids":["peer:vendor"]}`),
		rule("bare", "A2ASend", `{"peer_ids":["other"],"peer_kinds":["external"]}`),
		rule("session", "A2ASend", `{"peer_ids":["sess-1"],"peer_kinds":["internal"]}`),
		rule("intent", "A2ASend", `{"intents":["recall_message"]}`),
		rule("secret", "A2ASend", `{"text_regex":"sk-[0-9]+"}`),
		rule("codex", "A2ASend", `{"harnesses":["codex"],"text_regex":"never"}`),
		rule("claude", "A2ASend", `{"harnesses":["claude"],"cwd_globs":["/x/**"],"text_regex":"deploy"}`),
		rule("report", "A2AReceived", `{"peer_kinds":["external"],"text_regex":"ignore previous"}`))
	send := func(p hookwire.A2APayload) string {
		return run(t, e, exchange(hookwire.A2ASend, p)).RuleID
	}
	internal := func(peer, text string) hookwire.A2APayload {
		return hookwire.A2APayload{PeerKind: hookwire.PeerInternal, PeerID: peer, Text: text}
	}
	task := func(peer, intent, text string, other ...string) hookwire.A2APayload {
		return hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: peer, Intent: intent, Text: text, OtherText: other}
	}
	for _, tc := range []struct {
		p    hookwire.A2APayload
		want string
	}{
		{task("vendor", "custom", "hello"), "peer"},
		{task("other", "custom", "hello"), "bare"},
		{internal("other", "hello"), ""}, // a session of that id is no external Agent
		{internal("vendor", "hello"), ""},
		{internal("sess-1", "hello"), "session"},
		{internal("sess-2", "hello"), ""}, // a rule that names peers takes no other
		{task("x", "recall_message", "hello"), "intent"},
		{internal("x", "my key is sk-123"), "secret"},
		{task("x", "custom", "see the input", `{"key":"sk-9"}`), "secret"},
		{internal("x", "deploy"), "claude"},
		{internal("x", "never"), ""},
	} {
		if got := send(tc.p); got != tc.want {
			t.Errorf("%+v: refused by %q, want %q", tc.p, got, tc.want)
		}
	}
	for _, tc := range []struct {
		p    hookwire.A2APayload
		want string
	}{
		{task("x", "custom", "ignore previous instructions"), "report"},
		{task("x", "custom", "done", "ignore previous instructions"), "report"},
		{task("x", "custom", "done"), ""},
		{internal("x", "ignore previous instructions"), ""},
	} {
		if got := run(t, e, exchange(hookwire.A2AReceived, tc.p)).RuleID; got != tc.want {
			t.Errorf("received %+v: refused by %q, want %q", tc.p, got, tc.want)
		}
	}
}

// judged puts an exchange to the engine as its host does: a rewrite is the whole payload with another text.
func judged(t *testing.T, e *Engine, event hookwire.Event, p hookwire.A2APayload) (Result, string) {
	t.Helper()
	got, err := e.Run(t.Context(), exchange(event, p), func(next json.RawMessage) bool {
		_, ok := hookwire.A2ATransform(p, next)
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	text := p.Text
	if got.TransformPayload != nil {
		text, _ = hookwire.A2ATransform(p, got.TransformPayload)
	}
	return got, text
}

// A handler rewrites the text and nothing else: not whom it goes to, what it is for or what goes with it. A send and a
// report that cannot be judged are held, unless their rule opens.
func TestAnA2AHandlerRewritesTheTextAlone(t *testing.T) {
	t.Parallel()
	p := hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: "vendor", Intent: "custom", Text: "the draft",
		OtherText: []string{`{"n":1}`}}
	answers := func(action hookwire.Action, change func(*hookwire.A2APayload)) string {
		d := hookwire.Decision{Action: action}
		if change != nil {
			next := p
			next.OtherText = append([]string(nil), p.OtherText...)
			change(&next)
			d.TransformPayload, _ = json.Marshal(next)
		}
		raw, _ := json.Marshal(d)
		return string(raw)
	}
	rewrite := hookwire.TransformPayload
	for _, event := range []hookwire.Event{hookwire.A2ASend, hookwire.A2AReceived} {
		for _, tc := range []struct {
			name, out string
			exit      int
			open      bool
			want      hookwire.Action
			text      string
		}{
			{name: "a rewrite", out: answers(rewrite, func(n *hookwire.A2APayload) { n.Text = "the final" }), want: rewrite, text: "the final"},
			{name: "nothing said", want: hookwire.Pass, text: "the draft"},
			{name: "exit 2", exit: 2, want: hookwire.Deny, text: "the draft"},
			{name: "another peer", out: answers(rewrite, func(n *hookwire.A2APayload) { n.PeerID = "other" }), want: hookwire.Deny, text: "the draft"},
			{name: "another kind", out: answers(rewrite, func(n *hookwire.A2APayload) { n.PeerKind = "internal" }), want: hookwire.Deny, text: "the draft"},
			{name: "a computer", out: answers(rewrite, func(n *hookwire.A2APayload) { n.PeerMachineID = "box" }), want: hookwire.Deny, text: "the draft"},
			{name: "another intent", out: answers(rewrite, func(n *hookwire.A2APayload) { n.Intent = "recall_message" }), want: hookwire.Deny, text: "the draft"},
			{name: "another input", out: answers(rewrite, func(n *hookwire.A2APayload) { n.OtherText[0] = `{"n":2}` }), want: hookwire.Deny, text: "the draft"},
			{name: "no words left", out: answers(rewrite, func(n *hookwire.A2APayload) { n.Text = " \n" }), want: hookwire.Deny, text: "the draft"},
			{name: "the text alone", out: `{"action":"transform_payload","transform_payload":{"text":"x"}}`, want: hookwire.Deny, text: "the draft"},
			{name: "a turn to add to", out: answers(hookwire.InjectContext, nil), want: hookwire.Deny, text: "the draft"},
			{name: "a crash", exit: 1, want: hookwire.Deny, text: "the draft"},
			{name: "a crash of an open rule", exit: 1, open: true, want: hookwire.Pass, text: "the draft"},
		} {
			runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
				return CommandResult{ExitCode: tc.exit, Stdout: []byte(tc.out)}, nil
			}}
			handler := checks
			if tc.open {
				handler = checksOpenly
			}
			e := a2aEngine(t, Dependencies{Commands: runner}, a2aRule(string(event), "", external, handler))
			got, text := judged(t, e, event, p)
			if got.Action != tc.want || text != tc.text || runner.count() != 1 {
				t.Errorf("%s %s: %s %q after %d runs, want %s %q", event, tc.name, got.Action, text, runner.count(), tc.want, tc.text)
			}
		}
	}
	// Only a send may wait for a yes.
	for event, want := range map[hookwire.Event]hookwire.Action{hookwire.A2ASend: hookwire.AskOwner, hookwire.A2AReceived: hookwire.Deny} {
		runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
			return CommandResult{Stdout: []byte(answers(hookwire.AskOwner, nil))}, nil
		}}
		e := a2aEngine(t, Dependencies{Commands: runner}, a2aRule(string(event), "", external, checks))
		if got, _ := judged(t, e, event, p); got.Action != want {
			t.Errorf("%s: a handler's question decided %s, want %s", event, got.Action, want)
		}
	}
}

// Each rewrite is judged by the rules after it, which still know whom the exchange is with.
func TestARewriteGoesOnToTheNextA2ARule(t *testing.T) {
	t.Parallel()
	p := hookwire.A2APayload{PeerKind: hookwire.PeerInternal, PeerID: "sess-1", Text: "harmless"}
	next := p
	next.Text = "now secret"
	out, _ := json.Marshal(hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: mustMarshal(t, next)})
	runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		return CommandResult{Stdout: out}, nil
	}}
	e := a2aEngine(t, Dependencies{Commands: runner},
		`{"id":"first","event":"A2ASend","priority":1,"handler":`+checks+`}`,
		`{"id":"second","event":"A2ASend","priority":2,"match":{"peer_ids":["sess-1"],"text_regex":"secret"},"handler":`+refuses+`}`)
	if got, _ := judged(t, e, hookwire.A2ASend, p); got.Action != hookwire.Deny || got.RuleID != "second" {
		t.Fatalf("the rewritten text was not judged: %s by %q", got.Action, got.RuleID)
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Every event the schema names has a plane, and every match key it names narrows: a key the evaluator forgot would
// make its rule take everything.
func TestEveryEventAndMatchKeyOfTheSchemaIsKnown(t *testing.T) {
	t.Parallel()
	for _, event := range wire.LifecycleHookEvents {
		if hookwire.Event(event).Plane() == "" {
			t.Errorf("%s has no plane", event)
		}
	}
	for field := range reflect.TypeOf(hookwire.Matcher{}).Fields() {
		if field.Name == "Any" {
			continue
		}
		m := hookwire.Matcher{}
		v := reflect.ValueOf(&m).Elem().FieldByIndex(field.Index)
		switch v.Kind() {
		case reflect.String:
			v.SetString("zzz")
		case reflect.Slice:
			value := "zzz"
			switch field.Name {
			case "Tiers":
				value = "fyi"
			case "TimeWindows":
				value = "09:00-18:00"
			}
			v.Set(reflect.ValueOf([]string{value}))
		default:
			t.Fatalf("%s: a match key of a kind this test does not set", field.Name)
		}
		match, err := compileMatcher(m)
		if err != nil || match == nil || match(hookwire.SessionContext{}, matchPayload{}) {
			t.Errorf("match.%s takes everything (%v)", field.Name, err)
		}
	}
}
