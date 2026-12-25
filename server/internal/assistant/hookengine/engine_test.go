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
		r.Err().Error() != "hook plan (the owner's rule) refused this call: criteria required. Do not retry it unchanged." {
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
