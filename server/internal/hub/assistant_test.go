package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgentsList(t *testing.T) {
	h := newTestHub(t)
	m := newMachine(h, MachineConfig{ID: "box", Name: "Box", Kind: "local"})
	h.machines, h.byID["box"] = []*Machine{m}, m
	now := time.Now().UTC()
	m.sessions = []proto.Session{
		{SessionID: "aaaaaaaa-1", Title: "修登录", Cwd: "/code/app", Status: proto.StatusWorking, UpdatedAt: now, LastText: "正在跑测试"},
		{SessionID: "bbbbbbbb-2", Title: "旧的", Cwd: "/code/old", Status: proto.StatusIdle, UpdatedAt: now.Add(-time.Hour)},
	}
	connectAssistant(t, h)
	agents := func(args string) string {
		return textOf(h.callAssistantTool(context.Background(), m, "", "agents_list", json.RawMessage(args)))
	}
	// The default list puts what goes on first, then the idle Agents that follow-up work can go back to.
	out := agents(`{}`)
	working, idle := strings.Index(out, "session_id=aaaaaaaa-1 "), strings.Index(out, "session_id=bbbbbbbb-2 ")
	if working < 0 || idle < working || !strings.Contains(out, "正在跑测试") ||
		strings.Index(out, "Idle, live and at rest") > idle || !strings.Contains(out, "reuse=agent_send") {
		t.Fatalf("default list:\n%s", out)
	}
	if w := agents(`{"state":"working"}`); !strings.Contains(w, "修登录") || strings.Contains(w, "旧的") {
		t.Fatalf("working list:\n%s", w)
	}
	if all := agents(`{"state":"all","query":"old"}`); !strings.Contains(all, "旧的") || strings.Contains(all, "修登录") {
		t.Fatalf("query filter:\n%s", all)
	}
}

func TestAssistantToolsOnlyForAssistant(t *testing.T) {
	h := newTestHub(t)
	// The connectors' tools are the manager's: it says which are the assistant's only (lark_*).
	fakeExtOf(h).on(fakeConnectorTools, func(raw json.RawMessage) (any, error) {
		var a struct {
			Assistant bool `json:"assistant"`
		}
		_ = json.Unmarshal(raw, &a)
		tools := []proto.Tool{{Name: "examplenotes_search", InputSchema: json.RawMessage(`{"type":"object"}`)}}
		only := []proto.Tool{}
		if a.Assistant {
			only = append(only, proto.Tool{Name: "lark_search", InputSchema: json.RawMessage(`{"type":"object"}`)})
		}
		return map[string]any{"tools": tools, "assistant_tools": only}, nil
	})
	connectAssistant(t, h)
	for _, tool := range h.mcpTools(false) {
		if h.isAssistantTool(context.Background(), tool.Name) || strings.HasPrefix(tool.Name, "lark_") {
			t.Fatalf("%s leaked to ordinary sessions", tool.Name)
		}
	}
	names := map[string]bool{}
	for _, tool := range h.mcpTools(true) {
		names[tool.Name] = true
		var v any
		if err := json.Unmarshal(tool.InputSchema, &v); err != nil {
			t.Fatalf("%s schema: %v", tool.Name, err)
		}
	}
	for _, want := range []string{"task_review", "schedule_followup", "agents_list", "agent_read", "lark_search", "examplenotes_search"} {
		if !names[want] {
			t.Fatalf("assistant is missing %s", want)
		}
	}
	for _, retired := range []string{"ask_user", "notify_user", "task_decided"} {
		if names[retired] {
			t.Errorf("assistant advertises retired tool %s", retired)
		}
	}
}
