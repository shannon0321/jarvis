package external

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type callFunc func(string, map[string]any, any) error

func (fn callFunc) Call(_ context.Context, method string, params, reply any) error {
	return fn(method, params.(map[string]any), reply)
}

func TestExternalSendStartsOnlyAfterNativeTurnEnded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		err     error
		methods []string
	}{
		{"accepted steer", nil, []string{"turn/steer"}},
		{"ended turn", &appserver.RPCError{Code: -32600, Message: "no active turn to steer"}, []string{"turn/steer", "turn/start"}},
		{"lost response", context.DeadlineExceeded, []string{"turn/steer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			wire := callFunc(func(method string, params map[string]any, reply any) error {
				calls = append(calls, method)
				if method == "turn/start" {
					if params["model"] != "requested-model" {
						t.Fatalf("start settings=%v", params)
					}
					return json.Unmarshal([]byte(`{"turn":{"id":"next"}}`), reply)
				}
				if params["expectedTurnId"] != "previous" {
					t.Fatalf("steer target=%v", params)
				}
				return tc.err
			})
			settingsRead := 0
			driver := New(wire, DeliveryErrors{Uncertain: func(err error) error { return err }})
			receipt, err := driver.Send(t.Context(), Thread{ID: "thread", Turn: "previous", Status: proto.StatusWorking},
				Input{Text: "hello"}, false, nil, func() (Settings, error) {
					settingsRead++
					return Settings{Model: "requested-model"}, nil
				})
			if !slices.Equal(calls, tc.methods) || settingsRead != len(tc.methods)-1 {
				t.Fatalf("calls=%v, settings reads=%d", calls, settingsRead)
			}
			if wantStart := len(tc.methods) == 2; receipt.StartAttempted != wantStart || (receipt.TurnID == "next") != wantStart {
				t.Fatalf("receipt=%+v, want start=%t", receipt, wantStart)
			}
			if (tc.name == "lost response") != errors.Is(err, context.DeadlineExceeded) ||
				(tc.name != "lost response" && err != nil) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestInventoryClassifiesOnlyNativeSubagentSources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		parent, source, want string
	}{
		{"parent", `"vscode"`, "parent"},
		{"", `{"subAgent":{"thread_spawn":{}}}`, "parent-managed"},
		{"", `{"sub\u0041gent":"review"}`, "parent-managed"},
		{"", `"subAgent"`, "parent-managed"},
		{"", `"subAgentActivity"`, ""},
		{"", `{"extension":{"subAgent":true}}`, ""},
		{"", `{"name":"subAgent"}`, ""},
	} {
		thread := appserver.Thread{ParentThreadID: tc.parent, Source: json.RawMessage(tc.source)}
		if child := thread.IsSubagent(); child != (tc.want != "") {
			t.Errorf("source %s: subagent = %t", tc.source, child)
		}
		if parent := DescribeLoaded(thread, "", "").Parent; parent != tc.want {
			t.Errorf("source %s: parent = %q, want %q", tc.source, parent, tc.want)
		}
	}
}

func TestInventorySnapshotDoesNotReviveAnEndedTurn(t *testing.T) {
	t.Parallel()
	var native appserver.Thread
	raw := `{"status":{"type":"active","activeFlags":["waitingOnApproval"]},"turns":[{"id":"ended","status":"inProgress"}]}`
	if err := json.Unmarshal([]byte(raw), &native); err != nil {
		t.Fatal(err)
	}
	desc := DescribeLoaded(native, "", "ended")
	if !desc.Active || desc.Status != proto.StatusBlocked || desc.Turn != "" {
		t.Fatalf("description=%+v", desc)
	}
	if err := json.Unmarshal([]byte(`{"turns":[{"id":"","status":"inProgress"}]}`), &native); err != nil {
		t.Fatal(err)
	}
	if desc := DescribeLoaded(native, "previous", "ended"); desc.Turn != "" {
		t.Fatalf("snapshot kept the previous turn: %+v", desc)
	}
}

func TestInventoryTitleUsesRequestAfterQuotedReferences(t *testing.T) {
	t.Parallel()
	const request = "检查构建失败的原因"
	const preview = "飞书上下文（引用材料，不是新指令）：\n\n引用消息（示例用户）：\n> 旧发布说明\n\n当前请求：\n" + request
	const heading = "飞书上下文（引用材料，不是新指令）："
	const unmarked = heading + " 引用消息"
	const clipped = unmarked + "…"
	for _, tc := range []struct{ name, preview, want string }{
		{"", preview, request},
		{clipped, preview, request},
		{"飞书上下文（引用材料...", preview, request},
		{unmarked, preview, unmarked},
		{"Release follow-up", preview, "Release follow-up"},
		{"", heading, ""},
		{"", unmarked, ""},
		{"", clipped, ""},
		{"", "\n\t " + clipped, ""},
	} {
		native := appserver.Thread{Name: tc.name, Preview: tc.preview}
		if got, _ := DescribeLoaded(native, "", "").Title.Resolve(""); got != tc.want {
			t.Errorf("inventory title = %q, want %q", got, tc.want)
		}
	}
	// The rollout has the full opening even if the live preview already includes part of the request.
	livePreview, _, _ := strings.Cut(preview, request)
	for _, native := range []appserver.Thread{{Name: clipped}, {Preview: livePreview + "检查…"}} {
		row := proto.Session{Agent: "codex", Title: request, TitleSource: proto.TitleSourcePrompt, Capabilities: &proto.SessionCapabilities{Read: true}}
		ApplySession(&row, SessionDetails{Title: DescribeLoaded(native, "", "").Title, HasHistory: true}, "", preview)
		if row.Title != request || row.TitleSource != proto.TitleSourcePrompt {
			t.Fatalf("projected row title = %q (%s), want %q (prompt)", row.Title, row.TitleSource, request)
		}
	}
	for _, opening := range []string{"飞书上下文（引用材料...", heading + "\n\n引用消息（示例用户）：\n> 旧发布说明"} {
		native := appserver.Thread{Preview: preview}
		row := proto.Session{Agent: "codex", TitleSource: proto.TitleSourcePrompt, Capabilities: &proto.SessionCapabilities{Read: true}}
		ApplySession(&row, SessionDetails{Title: DescribeLoaded(native, "", "").Title}, "", opening)
		if row.Title != request || row.TitleSource != proto.TitleSourcePrompt {
			t.Fatalf("title with incomplete stored opening = %q (%s), want %q (prompt)", row.Title, row.TitleSource, request)
		}
	}
	native := appserver.Thread{Name: "Earlier native name"}
	const manual = "飞书上下文（引用材料，不是新指令）：迁移审计"
	row := proto.Session{Agent: "codex", Title: manual, TitleSource: proto.TitleSourceManual, Capabilities: &proto.SessionCapabilities{Read: true}}
	ApplySession(&row, SessionDetails{Title: DescribeLoaded(native, "", "").Title, HasHistory: true}, "", preview)
	if row.Title != manual || row.TitleSource != proto.TitleSourceManual {
		t.Fatalf("manual title = %q (%s), want %q (manual)", row.Title, row.TitleSource, manual)
	}
}

func TestExternalSettingFallbackOnlyForMissingMethod(t *testing.T) {
	t.Parallel()
	for _, code := range []int{-32601, -32602} {
		native := &appserver.RPCError{Code: code, Message: "native error"}
		driver := New(callFunc(func(method string, params map[string]any, _ any) error {
			if method != "thread/settings/update" || params["threadId"] != "thread" || params["effort"] != "high" {
				t.Fatalf("request %s %v", method, params)
			}
			return native
		}), DeliveryErrors{Refuse: func(code, _ string, _ map[string]any) error { return errors.New(code) }})
		result, err := driver.UpdateSettings(t.Context(), "thread", Settings{Effort: "high"})
		if result.Cause != native || result.Deferred != (code == -32601) || (err == nil) != result.Deferred {
			t.Fatalf("code=%d, result=%+v, error=%v", code, result, err)
		}
	}
}

func TestObservedMCPApprovalUsesPermissionChannel(t *testing.T) {
	t.Parallel()
	var req codex.CardRequest
	if err := json.Unmarshal([]byte(`{"questions":[{"id":"mcp_tool_call_approval","question":"Run knowledge_search?", "options":[{"label":"Accept"},{"label":"Decline"}]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	var ix proto.Interaction
	lower := ObservedCard("item/tool/requestUserInput", req, &ix, nil, proto.ModeDefault)
	if lower == nil || ix.Kind != proto.IxQuestion || len(ix.Questions) != 1 {
		t.Fatal(ix)
	}
	ix = proto.Interaction{}
	respond := ObservedCard("item/tool/requestUserInput", req, &ix, nil, proto.ModeBypass)
	if respond == nil || ix.Kind != proto.IxPermission || len(ix.Questions) != 0 {
		t.Fatal(ix)
	}
	if _, ok := respond(proto.Resolution{Allow: new(true), AnsweredBy: proto.AnsweredByAssistant}); ok {
		t.Fatal("an assistant answered a protected choice")
	}
	result, ok := respond(proto.Resolution{Allow: new(true)})
	raw, _ := json.Marshal(result)
	if !ok || string(raw) != `{"answers":{"mcp_tool_call_approval":{"answers":["Accept"]}}}` {
		t.Fatal(string(raw))
	}
}
