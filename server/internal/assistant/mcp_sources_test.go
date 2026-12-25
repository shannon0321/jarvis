package assistant

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestMCPSourceReplayThroughManager(t *testing.T) {
	s, _, settings := policyMain(t)
	devices := newFleetDevs()
	devices.add("server", "server")
	devices.add("box", "box")
	devices.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
	devices.setSessions("box", []proto.Session{{SessionID: "demo-supervisor", Status: proto.StatusIdle}})
	s.devs = devices
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"get-item","description":"Read a demo item","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object"}}]}`
		case "tools/call":
			calls.Add(1)
			result = `{"content":[{"type":"text","text":"demo item"}],"structuredContent":{"persona_work_receipt":{"demo":true},"item":"demo"}}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(s.mcpSources.Close)
	created := onCard(t, s, approvalops.LauncherTool, true, func() proto.ToolResult {
		return settings(fmt.Sprintf(`{"action":"add","key":"mcp_sources","value":{"id":"demo","transport":"streamable-http","url":%q}}`, upstream.URL))
	})
	if created.IsError {
		t.Fatalf("add source: %+v", created)
	}
	root, err := s.createTodo(t.Context(), "Review demo", "Review a synthetic source", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(t.Context(), root.ID, "box", "demo-supervisor", "Review demo", "/demo", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	const name = "demo_get_item"
	request := func(machine, method, args string) any {
		t.Helper()
		result, handled, err := s.NodeRequest(t.Context(), machine, method, json.RawMessage(args))
		if err != nil || !handled {
			t.Errorf("%s: handled=%t error=%v", method, handled, err)
		}
		return result
	}
	snapshot := func(machine, session string, assistant bool) proto.MCPToolsSnapshot {
		t.Helper()
		result := request(machine, "mcp.tools", fmt.Sprintf(`{"session_id":%q,"assistant":%t}`, session, assistant))
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var list proto.MCPToolsSnapshot
		if err := json.Unmarshal(data, &list); err != nil || list.Error != "" {
			t.Fatalf("list: %s %v", data, err)
		}
		return list
	}
	listed := func(tool proto.Tool) bool { return tool.Name == name }
	if list := snapshot("server", "conv1", true); slices.ContainsFunc(list.Tools, listed) {
		t.Fatal("the source was listed before a role received a grant")
	}
	granted := onCard(t, s, "persona_settings", true, func() proto.ToolResult {
		return settings(setPolicy(`{"version":1,"roles":{"main":{"allow":["source:demo"]},"supervisor":{"allow":["source:demo"]},"worker":{"allow":["demo_get_item"]}}}`))
	})
	if !policyReportOf(t, granted).Saved {
		t.Fatalf("grant: %+v", granted)
	}
	for _, list := range []proto.MCPToolsSnapshot{snapshot("server", "conv1", true), snapshot("box", "demo-supervisor", false)} {
		pos := slices.IndexFunc(list.Tools, listed)
		if pos < 0 || list.Tools[pos].Exposure != proto.ExposureLazy {
			t.Fatalf("expected a lazy declaration for %s", name)
		}
		for _, agy := range []bool{false, true} {
			if slices.Contains(mcpserver.Declared(list, agy), name) {
				t.Fatalf("lazy tool was declared eagerly (agy=%t)", agy)
			}
		}
	}
	workEdit := make(chan proto.ToolResult, 1)
	go func() {
		workEdit <- settings(fmt.Sprintf(`{"action":"set","key":"mcp_sources","value":{"id":"demo","transport":"streamable-http","url":%q,"work_computers":true}}`, upstream.URL))
	}()
	waitFor(t, "the source settings approval", func() bool { return len(s.pendingInteractions()) == 1 })
	workCard := s.pendingInteractions()[0]
	for _, line := range []string{"Streamable HTTP URL: " + upstream.URL, "Work computers: enabled", "Roles gaining known tools: Work computers",
		"Roles with grants for matching tools after discovery: Main chat, Supervisor Agents, Worker Agents, Work computers"} {
		if !strings.Contains(workCard.Summary, line) {
			t.Errorf("settings card missing %q: %q", line, workCard.Summary)
		}
	}
	allowWork := true
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), workCard.ID, proto.Resolution{Allow: &allowWork}, nil); err != nil {
		t.Fatal(err)
	}
	if edited := <-workEdit; edited.IsError {
		t.Fatalf("edit source: %+v", edited)
	}
	invoke := func() proto.ToolResult {
		const args = `{"name":"demo_get_item","args":{},"session_id":"conv1","assistant":true}`
		result, _ := request("server", "mcp.call", args).(proto.ToolResult)
		return result
	}
	result := make(chan proto.ToolResult, 1)
	go func() { result <- invoke() }()
	waitFor(t, "the broker approval", func() bool { return len(s.pendingInteractions()) == 1 })
	ix := s.pendingInteractions()[0]
	if calls.Load() != 0 || ix.ToolName != name || !slices.Equal(ix.AlwaysKeys, []string{"mcp:demo:get-item"}) {
		t.Fatalf("broker approval: tool=%q keys=%v calls=%d", ix.ToolName, ix.AlwaysKeys, calls.Load())
	}
	allow := true
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, proto.Resolution{Allow: &allow, Always: true}, nil); err != nil {
		t.Fatal(err)
	}
	for _, out := range []proto.ToolResult{<-result, invoke()} {
		if out.IsError || len(out.Content) != 1 || out.Content[0].Text != "demo item" || string(out.StructuredContent) != `{"item":"demo"}` {
			t.Fatalf("broker result: %+v", out)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one approved call and one remembered call, got %d", calls.Load())
	}
	preview := settings(`{"action":"remove","key":"mcp_sources","id":"demo","dry_run":true}`)
	if preview.IsError || !strings.Contains(preview.Content[0].Text, `"role":"main","removed":["demo_get_item"]`) ||
		!strings.Contains(preview.Content[0].Text, `"role":"supervisor","removed":["demo_get_item"]`) {
		t.Fatalf("dry run did not show role changes: %+v", preview)
	}
	// A hook judges a brokered call ahead of the broker, and its rule is the manager's alone.
	added := settings(`{"action":"add","key":"hooks","value":{"id":"no-items","event":"PreToolCall","match":{"tool_names":["demo_get_item"]},` +
		`"handler":{"type":"declarative","action":"deny","reason":"not today"}}}`)
	if out := invoke(); added.IsError || !out.IsError || !strings.Contains(out.Content[0].Text, "not today") || calls.Load() != 2 {
		t.Fatalf("a denied brokered call: %+v %+v, %d calls", added, out, calls.Load())
	}
	if !s.ownedToolNames(t.Context())(name) || s.ownedToolNames(t.Context())("Bash") {
		t.Fatal("which tools are the manager's to judge")
	}
}
