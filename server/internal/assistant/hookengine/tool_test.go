package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type stored []eval.Stored

func (s stored) Revision() uint64              { return 1 }
func (s stored) Rules() ([]eval.Stored, error) { return s, nil }

func ruleOf(t *testing.T, text string) eval.Stored {
	t.Helper()
	rule, err := eval.CheckRule(json.RawMessage(text))
	if err != nil {
		t.Fatal(err)
	}
	return eval.Stored{Rule: rule, Revision: 1}
}

type extensions []hookwire.RuleConfig

func (e extensions) HookRules(_ context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
	var out []hookwire.RuleConfig
	for _, r := range e {
		if r.Event == in.Event {
			out = append(out, r)
		}
	}
	return out
}
func (e extensions) CallExtension(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	return nil, nil
}

// A node is sent the manager's rules for its own events, without Persona's tools in them, as its build runs them.
func TestWhatANodeIsSent(t *testing.T) {
	t.Parallel()
	tripped := ruleOf(t, `{"id":"tripped","event":"PreToolCall","match":{"tool_names":["Bash"]},"handler":{"type":"command","command":["x"]}}`)
	tripped.Tripped = "it failed 5 times in a row"
	open := ruleOf(t, `{"id":"open","event":"PreToolCall","handler":{"type":"command","command":["x"],"failure_policy":"fail_open"}}`)
	open.Tripped = tripped.Tripped
	off := ruleOf(t, `{"id":"off","event":"PreToolCall","enabled":false,"handler":{"type":"declarative","action":"deny"}}`)
	relay := Relay{
		Extensions: extensions{{ID: "ext/a", Event: hookwire.PreToolCall, Match: hookwire.Matcher{ToolNames: []string{"agent_read"}},
			Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "ext"}}},
		Store: stored{tripped, open, off,
			ruleOf(t, `{"id":"mixed","event":"PreToolCall","meta":{"title":"t"},"match":{"tool_names":["Bash","agent_read","mcp__persona__todo_get","demo_write"]},"handler":{"type":"declarative","action":"deny"}}`),
			ruleOf(t, `{"id":"mine","event":"PreToolCall","match":{"tool_names":["mcp__persona__agent_read"]},"handler":{"type":"declarative","action":"deny"}}`),
			ruleOf(t, `{"id":"watch","event":"PreToolCall","mode":"observe","handler":{"type":"declarative","action":"pass"}}`),
			ruleOf(t, `{"id":"other","event":"TurnEnd","handler":{"type":"declarative","action":"continue_turn"}}`),
		},
		Owned: func() func(string) bool {
			return func(name string) bool {
				return name == "agent_read" || name == "demo_write" || strings.HasPrefix(name, "mcp__persona__")
			}
		},
	}
	sent := func(modern bool) []hookwire.RuleConfig {
		relay.Modern = modern
		out, handled, err := FromNode(t.Context(), relay, "box", hookwire.MethodRules, json.RawMessage(`{"session_id":"s","event":"PreToolCall"}`))
		if err != nil || !handled {
			t.Fatal(handled, err)
		}
		return out.([]hookwire.RuleConfig)
	}
	names := func(rules []hookwire.RuleConfig) []string {
		var out []string
		for _, r := range rules {
			out = append(out, r.ID+" "+string(r.Mode)+" "+strings.Join(r.Match.ToolNames, ","))
		}
		return out
	}
	old := sent(false)
	if got := names(old); !slices.Equal(got, []string{"tripped  Bash", "mixed  Bash"}) {
		t.Fatalf("an older node: %v", got)
	}
	// A rule the store keeps paused reaches a node as the refusal it fails to.
	if h := old[0].Handler; h.Type != hookwire.Declarative || h.Action != hookwire.Deny || !strings.Contains(h.Reason, "hook tripped is paused") {
		t.Fatalf("tripped: %+v", old[0])
	}
	if old[1].Meta != nil || old[1].Enabled != nil {
		t.Fatalf("an older node got new fields: %+v", old[1])
	}
	if got := names(sent(true)); !slices.Equal(got, []string{"tripped  Bash", "mixed  Bash", "watch observe "}) {
		t.Fatalf("a current node: %v", got)
	}
	// Rules of events other than tool calls keep their names.
	out, _, err := FromNode(t.Context(), relay, "box", hookwire.MethodRules, json.RawMessage(`{"session_id":"s","event":"TurnEnd"}`))
	if err != nil || len(out.([]hookwire.RuleConfig)) != 1 {
		t.Fatalf("%+v %v", out, err)
	}
}

// Persona's tools are taken out of every branch of a matcher, and a rule no native tool can meet is not sent.
func TestWhatANodeIsSentOfBranches(t *testing.T) {
	t.Parallel()
	relay := Relay{Store: stored{
		ruleOf(t, `{"id":"persona-only","event":"PreToolCall","match":{"any":[{"tool_names":["task_plan"]},{"any":[{"tool_names":["agent_send"]}]}]},"handler":{"type":"declarative","action":"deny"}}`),
		ruleOf(t, `{"id":"mixed","event":"PostToolCall","match":{"any":[{"tool_names":["task_plan"]},{"tool_names":["agent_send","Bash"]},{"command_regex":"rm"}]},"handler":{"type":"declarative","action":"deny"}}`),
	}, Owned: func() func(string) bool {
		return func(name string) bool { return name == "task_plan" || name == "agent_send" }
	}}
	for event, want := range map[hookwire.Event]string{hookwire.PreToolCall: "[]", hookwire.PostToolCall: `[{"any":[{"tool_names":["Bash"]},{"command_regex":"rm"}]}]`} {
		out, _, err := FromNode(t.Context(), relay, "box", hookwire.MethodRules, json.RawMessage(`{"session_id":"s","event":"`+string(event)+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		matches := []hookwire.Matcher{}
		for _, r := range out.([]hookwire.RuleConfig) {
			matches = append(matches, r.Match)
		}
		if got, _ := json.Marshal(matches); string(got) != want {
			t.Errorf("%s: %s, want %s", event, got, want)
		}
	}
}

// The tool gate: a denial and a refused question stop the call, a rewrite changes its arguments, notes reach its result,
// and a floor tool is held back by no rule.
func TestTheToolGate(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "hooks")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rules := `{"version":1,"hooks":[
		{"id":"deny","event":"PreToolCall","match":{"tool_names":["agent_archive"]},"handler":{"type":"declarative","action":"deny","reason":"kept"}},
		{"id":"ask","event":"PreToolCall","match":{"tool_names":["agent_send"]},"handler":{"type":"declarative","action":"ask_owner","reason":"sure?"}},
		{"id":"rewrite","event":"PreToolCall","match":{"tool_names":["todo_get"]},"handler":{"type":"declarative","action":"transform_payload",
			"transform_payload":{"tool_name":"todo_get","raw_tool_name":"mcp__persona__todo_get","tool_input":{"id":"two"}}}},
		{"id":"note","event":"PostToolCall","match":{"tool_names":["todo_get"]},"handler":{"type":"declarative","action":"inject_context","inject_context":[{"text":"noted"}]}},
		{"id":"floor","event":"PreToolCall","match":{"tool_names":["persona_settings"]},"handler":{"type":"declarative","action":"deny"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	e := New(Dependencies{Home: home})
	call := func(name string) ToolCall {
		return ToolCall{Session: hookwire.SessionContext{SessionID: "s"}, Name: name, Args: json.RawMessage(`{"id":"one"}`)}
	}
	refused := func(context.Context, hookwire.Action, string, string, json.RawMessage) error {
		return errors.New("not today")
	}
	var asked []string
	allowed := func(_ context.Context, action hookwire.Action, rule, reason string, input json.RawMessage) error {
		asked = append(asked, string(action)+" "+rule+" "+reason+" "+string(input))
		return nil
	}
	if !e.Judges(call("agent_archive")) || e.Judges(call("agents_list")) {
		t.Fatal("Judges")
	}
	if _, err := e.BeforeTool(t.Context(), call("agent_archive"), allowed); err == nil ||
		err.Error() != "hook deny (the owner's rule) refused this call: \"kept\". Do not retry it unchanged." {
		t.Fatalf("deny: %v", err)
	}
	if _, err := e.BeforeTool(t.Context(), call("agent_send"), refused); err == nil || err.Error() != "not today" {
		t.Fatalf("refused: %v", err)
	}
	if _, err := e.BeforeTool(t.Context(), call("agent_send"), nil); err == nil {
		t.Fatal("nobody to ask, and it ran")
	}
	v, err := e.BeforeTool(t.Context(), call("agent_send"), allowed)
	if err != nil || string(v.Args) != `{"id":"one"}` || !slices.Equal(asked, []string{`ask_owner ask sure? {"id":"one"}`}) {
		t.Fatalf("allowed: %s %v %v", v.Args, err, asked)
	}
	v, err = e.BeforeTool(t.Context(), call("todo_get"), allowed)
	if err != nil || string(v.Args) != `{"id":"two"}` {
		t.Fatalf("rewritten: %s %v", v.Args, err)
	}
	got := e.AfterTool(t.Context(), call("todo_get"), v, proto.TextResult("done", false))
	if len(got.Content) != 2 || got.Content[1].Text != "noted" {
		t.Fatalf("notes: %+v", got)
	}
	floor := call("persona_settings")
	floor.Floor = true
	if _, err := e.BeforeTool(t.Context(), floor, nil); err != nil {
		t.Fatalf("a floor tool was held back: %v", err)
	}
}
