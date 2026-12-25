package toolreg

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type allowNames []string

func (p allowNames) Order() []string { return p }
func (p allowNames) Select(name string, _ []string, _ bool) (string, json.RawMessage, bool) {
	return "", nil, slices.Contains(p, name)
}

func TestRegistryUsesOnePermissionForDiscoveryAndInvocation(t *testing.T) {
	t.Parallel()
	var calls []string
	accept := func(_ context.Context, _ CallContext, name string, _ json.RawMessage) (proto.ToolResult, error) {
		calls = append(calls, name)
		return proto.TextResult(name, false), nil
	}
	providers := BuiltinProviders(func(ToolManifest) Handler { return accept })
	ext := Extensions([]proto.Tool{{Name: "connector_read", Description: "Connector text", InputSchema: json.RawMessage(`{"type":"object"}`)}}, "extension:shared", accept)
	r := New(append(providers, ext)...)
	for _, work := range []bool{false, true} {
		s := Session{Policy: allowNames{"report_to_supervisor", "agent_read", "connector_read"}, WorkNode: work}
		list := r.Catalog(s, nil)
		want := []string{"report_to_supervisor"}
		if !work {
			want = append(want, "agent_read", "connector_read")
		}
		var names []string
		for _, tool := range list {
			names = append(names, tool.Name)
			if _, err := r.Invoke(t.Context(), s, CallContext{}, tool.Name, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(names, want) || !slices.Equal(calls, want) {
			t.Fatalf("work=%v: list=%v called=%v want=%v", work, names, calls, want)
		}
		calls = nil
		if _, err := r.Invoke(t.Context(), s, CallContext{}, "task_plan", nil, accept, nil); err == nil {
			t.Fatal("invocation admitted a tool absent from the effective policy")
		}
	}
}

func TestCommandOnlyToolIsCallableWithoutADeclaration(t *testing.T) {
	t.Parallel()
	r := New(BuiltinProviders(func(ToolManifest) Handler {
		return func(_ context.Context, _ CallContext, name string, _ json.RawMessage) (proto.ToolResult, error) {
			return proto.TextResult(name, false), nil
		}
	})...)
	s := Session{Policy: allowNames{"secret_store"}}
	if tools := r.Catalog(s, nil); len(tools) != 0 {
		t.Fatalf("CLI-only tool leaked into discovery: %v", tools)
	}
	if res, err := r.Invoke(t.Context(), s, CallContext{}, "secret_store", nil, nil, nil); err != nil || res.Content[0].Text != "secret_store" {
		t.Fatalf("secret_store: %+v, %v", res, err)
	}
}

func TestRegistryPreservesWorkReceiptOnError(t *testing.T) {
	t.Parallel()
	want := proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "worker",
		InputID: "op-1", At: "input:op-1", Delivery: proto.InputUnconfirmed}
	providers := BuiltinProviders(func(ToolManifest) Handler {
		return func(_ context.Context, _ CallContext, _ string, _ json.RawMessage) (proto.ToolResult, error) {
			return WorkResult("", want, errors.New("the node's reply was lost"))
		}
	})
	r := New(providers...)
	result := Result(r.Invoke(t.Context(), Session{Policy: allowNames{"agent_send"}}, CallContext{}, "agent_send", nil, nil, nil))
	var payload map[string]proto.WorkReceipt
	if err := json.Unmarshal(result.StructuredContent, &payload); err != nil || len(payload) != 1 ||
		!result.IsError || result.Content[0].Text != "the node's reply was lost" {
		t.Fatalf("result lost the paired dispatch error and evidence: %+v, %v", result, err)
	}
	got := payload["persona_work_receipt"]
	if got.Tool != want.Tool || got.V != want.V || got.MachineID != want.MachineID || got.SessionID != want.SessionID ||
		got.InputID != want.InputID || got.At != want.At || got.Delivery != want.Delivery || got.TodoID != "" {
		t.Fatalf("receipt = %+v, want %+v", got, want)
	}
}

func TestCoreNamesPromotesMachineExecAndDefersLowFrequencyTools(t *testing.T) {
	t.Parallel()
	core := CoreNames()
	if got := slices.Index(core, "machine_exec"); got != 3 {
		t.Fatalf("machine_exec core index = %d in %v, want 3", got, core)
	}
	for _, lazy := range slices.Concat(
		[]string{"computer_run", "computer_state", "browser_look", "browser_run",
			"schedule_followup", "schedule_update", "schedule_state_set", "schedule_cancel", "machine_redeploy"},
		assistantwire.ConditionTools,
	) {
		if slices.Contains(core, lazy) {
			t.Errorf("low-frequency tool %q unexpectedly in CoreNames: %v", lazy, core)
		}
	}
	for _, planning := range []string{"task_plan", "todo_list", "todo_create", "list_followups"} {
		if !slices.Contains(core, planning) {
			t.Errorf("planning tool %q missing from CoreNames: %v", planning, core)
		}
	}
	ext := Extensions([]proto.Tool{
		{Name: "computer_run"}, {Name: "computer_state"}, {Name: "browser_look"}, {Name: "browser_run"},
	}, "extension:assistant", nil)
	for _, entry := range ext.Manifests() {
		if entry.CoreRankHint != 0 {
			t.Errorf("extension %q CoreRankHint = %d, want 0", entry.Name, entry.CoreRankHint)
		}
	}
}

func TestMarkLoadingDefersNonEagerRoleTools(t *testing.T) {
	t.Parallel()
	r := New(BuiltinProviders(nil)...)
	in := []proto.Tool{
		{Name: "report_to_supervisor", CoreRank: 2, Fill: true},
		{Name: "watch_register"},
		{Name: "a2a_sessions"},
	}
	eager := func(name string) bool { return name == "report_to_supervisor" }
	marked := MarkLoading(r, in, Loading{EagerNames: eager})
	if marked[0].DeferLoading || !marked[1].DeferLoading || !marked[2].DeferLoading {
		t.Fatalf("role defer flags = %+v", marked)
	}
	for _, tool := range marked {
		if tool.CoreRank != 0 || tool.Fill || tool.WorkGuideTool {
			t.Errorf("non-assistant tool carried ranking metadata: %+v", tool)
		}
	}
	all := MarkLoading(r, in, Loading{LoadAll: true, EagerNames: eager})
	for _, tool := range all {
		if tool.DeferLoading {
			t.Errorf("LoadAll=true left %q deferred", tool.Name)
		}
	}
}

// A tool's catalog error reaches the model in English, whatever the language its default text is in.
func TestResultRendersCatalogErrorsInEnglish(t *testing.T) {
	t.Parallel()
	err := i18n.Err("assistant-tasks.adopt_failed", i18n.Args{"reason": "boom"})
	got := Result(proto.ToolResult{}, err)
	if want := i18n.T(i18n.En, "assistant-tasks.adopt_failed", i18n.Args{"reason": "boom"}); !got.IsError || got.Content[0].Text != want || want == err.Error() {
		t.Fatalf("result %+v, want %q", got, want)
	}
}
