package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

func TestAnEvaluationThatFailsIsNotAPass(t *testing.T) {
	t.Parallel()
	e := &Engine{evaluator: eval.New(eval.Dependencies{Providers: []eval.Provider{{ID: "gate", Event: hookwire.TaskReviewed,
		Evaluate: func(context.Context, hookwire.Invocation) (hookwire.Decision, error) {
			return hookwire.Decision{}, errors.New("gate could not answer")
		}}}})}
	err := e.Check(t.Context(), hookwire.TaskReviewed, hookwire.SessionContext{}, struct{}{}).Err()
	if err == nil || err.Error() != "gate could not answer" {
		t.Fatalf("check = %v", err)
	}
}

func TestManagerRulesApplyAtOrchestrationBoundaries(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "hooks")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	err := os.WriteFile(filepath.Join(dir, "manager.json"), []byte(`{"version":1,"hooks":[
		{"id":"plan","event":"TaskPlanned","handler":{"type":"declarative","action":"deny","reason":"criteria required"}},
		{"id":"report","event":"TaskSignalRaised","match":{"signal_kinds":["report.progress"]},"handler":{"type":"declarative","action":"suppress"}},
		{"id":"review","event":"TaskReviewed","handler":{"type":"declarative","action":"pass","emit_messages":[{"summary":"reviewed"}]}},
		{"id":"escalation","event":"OwnerEscalated","handler":{"type":"declarative","action":"transform_payload","transform_payload":{"todo_id":"one","reason":"decision needed","urgent":true}}}
	]}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	e := New(Dependencies{Home: home})
	session := hookwire.SessionContext{TodoID: "one"}
	if r := e.Check(t.Context(), hookwire.TaskPlanned, session, map[string]any{}); r.Action != hookwire.Deny ||
		r.Err().Error() != "hook plan (the owner's rule) refused this call: \"criteria required\". Do not retry it unchanged." {
		t.Fatalf("planning: %+v", r)
	}
	if _, r := e.Signal(t.Context(), session, "report.progress", "ongoing", nil); r.Action != hookwire.Suppress {
		t.Fatalf("signal: %+v", r)
	}
	if r := e.Check(t.Context(), hookwire.TaskReviewed, session, json.RawMessage(`{"verdict":"accepted"}`)); len(r.EmitMessages) != 1 || r.EmitMessages[0].Summary != "reviewed" {
		t.Fatalf("review: %+v", r)
	}
	if a, _ := e.Escalation(t.Context(), session, Escalation{TodoID: "one", Reason: "before"}); !a.Urgent || a.Reason != "decision needed" {
		t.Fatalf("escalation: %+v", a)
	}
}

// extensionRules contributes the rules it is given.
type extensionRules []hookwire.RuleConfig

func (r extensionRules) HookRules(context.Context, hookwire.Invocation) []hookwire.RuleConfig {
	return r
}

func (extensionRules) CallExtension(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	return nil, nil
}

// An Inbox match key on a tool event never reaches a computer: an older build would drop it and run the rule on every
// call.
func TestARuleWithAnInboxKeyIsNotSentToAComputer(t *testing.T) {
	t.Parallel()
	ext := extensionRules{
		{ID: "demo/inbox-key", Event: hookwire.PreToolCall, Match: hookwire.Matcher{Senders: []string{"bot"}}, Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}},
		{ID: "demo/plain", Event: hookwire.PreToolCall, Match: hookwire.Matcher{ToolNames: []string{"Bash"}}, Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}},
	}
	got, _, err := FromNode(t.Context(), Relay{Extensions: ext, Modern: true}, "box", hookwire.MethodRules,
		json.RawMessage(`{"session_id":"s1","event":"PreToolCall"}`))
	if rules, ok := got.([]hookwire.RuleConfig); err != nil || !ok || len(rules) != 1 || rules[0].ID != "demo/plain" {
		t.Fatalf("%+v %v", got, err)
	}
}

// countedRules is a rule store that counts its reads.
type countedRules struct {
	rules []eval.Stored
	reads int
}

func (s *countedRules) Revision() uint64 { return 1 }

func (s *countedRules) Rules() ([]eval.Stored, error) {
	s.reads++
	return s.rules, nil
}

// The Inbox's gate is asked under the Inbox's lock and only reads what is compiled, so an engine compiles its rules as
// it is built: the first item is gated, and the gate itself reads nothing.
func TestTheInboxGateIsCompiledWithTheEngine(t *testing.T) {
	t.Parallel()
	rule, err := eval.CheckRule(json.RawMessage(`{"id":"file","event":"InboxReceived","match":{"sources":["github"]},` +
		`"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"archive":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	store := &countedRules{rules: []eval.Stored{{Rule: rule, Revision: 1}}}
	e := New(Dependencies{Store: store, Logf: t.Logf})
	if store.reads != 1 {
		t.Fatalf("%d reads as it was built", store.reads)
	}
	_, by := e.InboxGate(hookwire.Invocation{Event: hookwire.InboxReceived, Payload: json.RawMessage(`{"source":"github"}`)}, nil)
	if by != "file" || store.reads != 1 {
		t.Fatalf("decided by %q, %d reads", by, store.reads)
	}
}

// A computer is sent the rules of an event that only watches with the observe mode written, so one older than that
// watching runs none as a gate, and one older than modes is sent none.
func TestRulesOfAWatchOnlyEventReachAComputerAsObservers(t *testing.T) {
	t.Parallel()
	store := &countedRules{rules: []eval.Stored{{Revision: 1, Rule: hookwire.RuleConfig{ID: "log", Event: hookwire.SessionStart,
		Handler: hookwire.HandlerConfig{Type: hookwire.Command, Command: []string{"/bin/true"}}}}}}
	ext := extensionRules{{ID: "demo/start", Event: hookwire.SessionStart, Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}}}
	for _, modern := range []bool{true, false} {
		got, _, err := FromNode(t.Context(), Relay{Extensions: ext, Store: store, Modern: modern}, "box", hookwire.MethodRules,
			json.RawMessage(`{"session_id":"s1","event":"SessionStart"}`))
		rules, ok := got.([]hookwire.RuleConfig)
		if err != nil || !ok || modern != (len(rules) == 2) || !modern && len(rules) != 0 {
			t.Fatalf("modern %v: %+v %v", modern, got, err)
		}
		for _, rule := range rules {
			if rule.Mode != hookwire.ModeObserve {
				t.Fatalf("%s sent as %q", rule.ID, rule.Mode)
			}
		}
	}
	if ext[0].Mode != "" {
		t.Fatalf("the extension's own rule was rewritten: %+v", ext[0])
	}
}
