package toolreg

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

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

func TestMarkLoadingDeclaresTheRankedAndDefersTheRest(t *testing.T) {
	t.Parallel()
	r := New(BuiltinProviders(nil)...)
	in := []proto.Tool{{Name: "watch_register", CoreRank: 7, Fill: true}, {Name: "agent_read"}, {Name: "machines_list"},
		{Name: "report_to_supervisor", DeferLoading: true}}
	ranks := map[string]int{"report_to_supervisor": 1, "agent_read": 2}
	check := func(what string, got []proto.Tool, want []proto.Tool) {
		t.Helper()
		for i, tool := range got {
			w := want[i]
			w.Exposure = proto.ExposureEager
			if w.CoreRank == 0 {
				w.Exposure, w.DeferLoading = proto.ExposureLazy, true
			}
			w.Name = tool.Name
			if !reflect.DeepEqual(tool, w) {
				t.Errorf("%s: %s = %+v, want %+v", what, tool.Name, tool, w)
			}
		}
	}
	check("ranked", MarkLoading(r, in, Loading{Ranks: ranks, WorkGuide: true}),
		[]proto.Tool{{}, {CoreRank: 2, WorkGuideTool: true}, {}, {CoreRank: 1}})
	check("all", MarkLoading(r, in, Loading{Ranks: ranks, All: true}),
		[]proto.Tool{{CoreRank: 3, Fill: true}, {CoreRank: 2}, {CoreRank: 4, Fill: true}, {CoreRank: 1}})
	if in[0].CoreRank != 7 || !in[3].DeferLoading {
		t.Fatalf("the given list changed: %+v", in)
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

func TestDynamicCatalogCannotShadowBuiltins(t *testing.T) {
	t.Parallel()
	builtins := BuiltinProviders(func(ToolManifest) Handler {
		return func(context.Context, CallContext, string, json.RawMessage) (proto.ToolResult, error) {
			return proto.TextResult("built-in", false), nil
		}
	})
	schema := json.RawMessage(`{"type":"object"}`)
	demo := Dynamic([]ToolManifest{{Name: "agent_read", Domain: "mcp"}, {Name: "demo_get", Domain: "mcp"},
		{Name: "demo_get", Domain: "mcp"}}, []proto.Tool{{Name: "agent_read", Description: "collision"},
		{Name: "demo_get", InputSchema: schema}}, nil)
	registry := New(append([]ToolProvider{demo}, builtins...)...)
	session := Session{Policy: allowNames{"agent_read", "demo_get"}, ExtensionTags: []string{"extension:shared"}}
	list := registry.Catalog(session, nil)
	if len(list) != 2 || list[0].Name != "agent_read" || list[0].Description == "collision" ||
		list[1].Name != "demo_get" || string(list[1].InputSchema) != string(schema) {
		t.Fatalf("catalog = %+v", list)
	}
	res, err := registry.Invoke(t.Context(), session, CallContext{}, "agent_read", nil,
		func(context.Context, CallContext, string, json.RawMessage) (proto.ToolResult, error) {
			t.Fatal("extension shadowed the built-in")
			return proto.ToolResult{}, nil
		}, nil)
	if err != nil || res.Content[0].Text != "built-in" {
		t.Fatalf("built-in result %+v, %v", res, err)
	}
}
