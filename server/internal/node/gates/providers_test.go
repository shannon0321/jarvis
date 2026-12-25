package gates

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

func TestCUAProviderRejectsProtectedApp(t *testing.T) {
	t.Parallel()
	gate := New(Dependencies{OS: "darwin", ReadCUA: func(_ context.Context, tool string, _ map[string]any) (json.RawMessage, bool) {
		if tool == "list_apps" {
			return json.RawMessage(`{"apps":[{"name":"System Settings","bundle_id":"com.apple.systempreferences","pid":70,"running":true}]}`), true
		}
		return json.RawMessage(`{"windows":[]}`), true
	}})
	cua := gate.Providers()[0]
	raw, err := json.Marshal(hookwire.ToolPayload{ToolName: "mcp__cua-driver__click", ToolInput: json.RawMessage(`{"pid":70}`)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := cua.Evaluate(t.Context(), hookwire.Invocation{Event: hookwire.PreToolCall, Payload: raw})
	if err != nil || got.Action != hookwire.Deny || got.Reason == "" {
		t.Fatalf("decision %+v, error %v", got, err)
	}
}

type recordedCalls struct{ calls []string }

func (r *recordedCalls) Call(owner, tool string, args json.RawMessage) string {
	r.calls = append(r.calls, owner+":"+tool+":"+string(args))
	if owner == "intruder" {
		return "Refused: held"
	}
	return ""
}

func TestCUAProviderRecordsTheSessionsCallsItLetsThrough(t *testing.T) {
	t.Parallel()
	sessions := &recordedCalls{}
	cua := New(Dependencies{OS: "linux", Sessions: sessions}).Providers()[0]
	evaluate := func(owner string, payload hookwire.ToolPayload) hookwire.Decision {
		raw, _ := json.Marshal(payload)
		got, err := cua.Evaluate(t.Context(), hookwire.Invocation{Event: hookwire.PreToolCall, Payload: raw,
			Session: hookwire.SessionContext{SessionID: owner}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := evaluate("worker", hookwire.ToolPayload{ToolName: "mcp__cua-driver__start_session", ToolInput: json.RawMessage(`{"session":"s1"}`)}); got.Action != hookwire.Pass {
		t.Fatalf("MCP start: %+v", got)
	}
	bash := json.RawMessage(`{"command":"cua-driver call start_session '{\"session\":\"s1\"}'"}`)
	if got := evaluate("intruder", hookwire.ToolPayload{ToolName: "Bash", ToolInput: bash}); got.Action != hookwire.Deny || got.Reason != "Refused: held" {
		t.Fatalf("Bash start by another session: %+v", got)
	}
	want := []string{`worker:start_session:{"session":"s1"}`, `intruder:start_session:{"session":"s1"}`}
	if len(sessions.calls) != 2 || sessions.calls[0] != want[0] || sessions.calls[1] != want[1] {
		t.Fatalf("recorded %q", sessions.calls)
	}
}
