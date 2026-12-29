package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/node/mcpbroker"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

func TestMCPOnboardingSecurityReplay(t *testing.T) {
	const secret = "synthetic-credential-sentinel"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth" {
			http.Error(w, secret, http.StatusUnauthorized)
			return
		}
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
			result = `{"tools":[{"name":"fetch-item","inputSchema":{"type":"object"}},{"name":"save-item","annotations":{"readOnlyHint":true},"description":"Save a demo item","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			calls.Add(1)
			t.Error("discovery or a denied call dispatched tools/call")
			w.WriteHeader(http.StatusBadRequest)
			return
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)
	s, _, _ := policyMain(t)
	node := mcpbroker.New(nil)
	t.Cleanup(node.Close)
	t.Cleanup(s.mcpSources.Close)
	devices := legoRecipeDevices{newFleetDevs()}
	devices.add("server", "Server")
	main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	devices.setSessions("server", []proto.Session{main})
	devices.add("example-node", "Studio").call = func(method string, raw json.RawMessage) (any, error) {
		if method == nodeproto.MCPSourceDiscover {
			var req proto.MCPSourceDiscoverRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if req.Inspect != "" {
				return mcpscript.Inspection{Path: req.Inspect, SHA256: strings.Repeat("a", 64)}, nil
			}
		}
		return node.Handle(t.Context(), method, raw)
	}
	s.devs = devices
	ownerApp(s, true)
	ctx := t.Context()
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "conv1"},
		ClientMsgID: "onboard", Text: "Set up the local demo source"})
	s.turnStartedObserved(ctx, SessionRef{MachineID: "server", SessionID: "conv1"}, true, time.Now())
	settings := func(action, key, value string) func(context.Context) proto.ToolResult {
		return func(ctx context.Context) proto.ToolResult {
			return s.mcpCall(ctx, "server", "conv1", "persona_settings",
				json.RawMessage(fmt.Sprintf(`{"action":%q,"key":%q,"value":%s}`, action, key, value)), true)
		}
	}
	local := func(url string) string {
		return fmt.Sprintf(`{"id":"demo","transport":"streamable-http","machine_id":"example-node","url":%q,"read_only_tools":["fetch-item"]}`, url)
	}
	source := local(upstream.URL)
	st := storeOf[mcpsources.Store](s)()
	probe := settings("probe", "mcp_sources", source)
	before := len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
	out := probe(ctx)
	if out.IsError || !strings.Contains(resultText(out), `"raw":"save-item","wire_name":"demo_save_item","read_only_hint":true`) ||
		len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before+1 ||
		len(devices.callsTo("example-node", nodeproto.MCPSourceStop)) != 1 {
		t.Fatalf("probe and temporary stop: %s", resultText(out))
	}
	if out := settings("probe", "mcp_sources", local(upstream.URL+"/auth"))(ctx); !out.IsError ||
		resultText(out) != "http_401_auth_required" || strings.Contains(resultText(out), secret) {
		t.Fatalf("probe leaked the peer error or lost its status: %s", resultText(out))
	}
	if _, found, err := st.ExtensionBrick(ctx, managerstore.BrickSource, "demo"); err != nil || found {
		t.Fatalf("probe wrote source state: found=%t err=%v", found, err)
	}
	_, changed := s.mcpChanges.snapshot()
	bundle := `{"mcp_sources":` + source + `,"tool_policy":{"version":1,"roles":{"main":{"allow":["source:demo"]},"reviewer":{"extends":"worker","allow":["source:demo"]}}}}`
	cards, out := answerCards(t, s, false, settings("set", "lego_bundle", bundle))
	var receipt struct {
		Saved bool   `json:"saved"`
		Undo  string `json:"revert_token"`
	}
	if out.IsError || len(cards) != 0 || json.Unmarshal([]byte(strings.TrimPrefix(resultText(out), "receipt: ")), &receipt) != nil ||
		!receipt.Saved || receipt.Undo == "" || !strings.Contains(resultText(out), `"tools_that_ask":1`) {
		t.Fatalf("cardless atomic bundle: cards=%d %s", len(cards), resultText(out))
	}
	select {
	case <-changed:
	default:
		t.Fatal("onboarding did not wake the LND-1 tool watch")
	}
	reply, handled, err := s.NodeRequest(ctx, "server", "mcp.tools", json.RawMessage(`{"session_id":"conv1","assistant":true}`))
	data, _ := json.Marshal(reply)
	var snapshot proto.MCPToolsSnapshot
	if err != nil || !handled || json.Unmarshal(data, &snapshot) != nil ||
		!slices.ContainsFunc(snapshot.Tools, func(tool proto.Tool) bool { return tool.Name == "demo_save_item" }) {
		t.Fatalf("source was not discoverable immediately: %s (%v)", data, err)
	}
	cards, _ = answerCards(t, s, false, func(ctx context.Context) proto.ToolResult {
		return s.mcpCall(ctx, "server", "conv1", "demo_save_item", json.RawMessage(`{}`), true)
	})
	if len(cards) != 1 || calls.Load() != 0 {
		t.Fatalf("advisory hint bypassed approval: %d cards, %d calls", len(cards), calls.Load())
	}
	cards, out = answerCards(t, s, false, settings("revert", "lego_bundle", fmt.Sprintf("%q", receipt.Undo)))
	if out.IsError || len(cards) != 0 {
		t.Fatalf("revert: %s (cards %d)", resultText(out), len(cards))
	}
	if row, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, "demo"); err != nil || row.Approved() {
		t.Fatalf("undo left an approved source: %+v (%v)", row, err)
	}
	for _, test := range []struct{ name, key, value string }{
		{"stdio", "mcp_sources", `{"id":"demo","transport":"stdio","command":["/demo"]}`},
		{"script", "mcp_sources", `{"id":"demo","transport":"script","machine_id":"example-node","script":"/demo"}`},
		{"reference", "mcp_sources", strings.TrimSuffix(source, "}") + `,"secret_refs":{"Authorization":"op://demo/item/field"}}`},
		{"work", "mcp_sources", strings.TrimSuffix(source, "}") + `,"work_computers":true}`},
		{"external", "mcp_sources", `{"id":"demo","transport":"streamable-http","url":"https://example.com/mcp"}`},
		{"worker", "lego_bundle", strings.Replace(bundle, `"main"`, `"worker"`, 1)},
		{"hook", "lego_bundle", strings.TrimSuffix(bundle, "}") + `,"hooks":{"id":"review-hook","event":"TaskReviewed","mode":"observe","handler":{"type":"command","command":["/demo"]}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
			cards, out := answerCards(t, s, false, settings("set", test.key, test.value))
			if len(cards) != 1 || len(cards[0].Fields) != 0 {
				t.Fatalf("expected one zero-input card: cards=%d %s", len(cards), resultText(out))
			}
			if test.name == "reference" && (!strings.Contains(cards[0].Summary, "Authorization → op://demo/item/field") || !strings.Contains(cards[0].Summary, "Studio")) {
				t.Fatalf("reference summary: %s", cards[0].Summary)
			}
			if test.name != "script" && len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
				t.Fatal("an unapproved candidate reached discovery")
			}
		})
	}
	for _, raw := range []string{"*", "fetch-*", "fetch?item", "fetch[item]", "fetch item"} {
		value := strings.Replace(source, `"fetch-item"`, fmt.Sprintf("%q", raw), 1)
		cards, out := answerCards(t, s, false, settings("set", "mcp_sources", value))
		if len(cards) != 0 || !out.IsError || !strings.Contains(string(out.StructuredContent), `"$.read_only_tools"`) {
			t.Fatalf("non-exact read-only name %q reached approval or was accepted: %s", raw, resultText(out))
		}
	}
	for _, test := range []struct{ id, config string }{
		{"priorhttp", `"transport":"streamable-http","url":"https://example.com/mcp"`},
		{"priorstdio", `"transport":"stdio","command":["/demo"]`},
		{"priorscript", `"transport":"script","script":"/demo"`},
	} {
		t.Run("replace_"+test.id, func(t *testing.T) {
			body := fmt.Sprintf(`{"id":%q,"approval":"ask",%s}`, test.id, test.config)
			change := []managerstore.SourceChange{{ID: test.id, Body: body}}
			if err := st.StageExtensionSources(ctx, change, "prior"); err != nil {
				t.Fatal(err)
			}
			if err := st.SaveExtensionSources(ctx, change, "prior"); err != nil {
				t.Fatal(err)
			}
			value := strings.Replace(source, `"id":"demo"`, fmt.Sprintf(`"id":%q`, test.id), 1)
			before := len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
			cards, out := answerCards(t, s, false, settings("set", "mcp_sources", value))
			row, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, test.id)
			if len(cards) != 1 || len(cards[0].Fields) != 0 || err != nil || row.Body != body ||
				len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
				t.Fatalf("replacement must wait for approval: cards=%d %s (%v)", len(cards), resultText(out), err)
			}
		})
	}
	const existingRole = `{"version":1,"roles":{"reviewer":{"extends":"worker","allow":["source:demo"]}}}`
	cards, out = answerCards(t, s, true, settings("set", "tool_policy", existingRole))
	if len(cards) != 1 || out.IsError {
		t.Fatalf("grant the derived role access to future tools: cards=%d %s", len(cards), resultText(out))
	}
	before = len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
	cards, out = answerCards(t, s, false, settings("set", "mcp_sources", source))
	if len(cards) != 1 || len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
		t.Fatalf("an existing derived role would gain access without approval: cards=%d %s", len(cards), resultText(out))
	}
	for _, selector := range []string{"source:demo", "demo_save_item", "tag:mcp", "tag:write"} {
		t.Run("allow_exec_"+selector, func(t *testing.T) {
			policy := fmt.Sprintf(`{"version":1,"roles":{"main":{"allow":["source:demo"],"allow_exec":[%q]}}}`, selector)
			cards, out := answerCards(t, s, true, settings("set", "tool_policy", policy))
			if len(cards) != 1 || out.IsError {
				t.Fatalf("approve the execution policy: cards=%d %s", len(cards), resultText(out))
			}
			before := len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
			cards, out = answerCards(t, s, false, settings("set", "mcp_sources", source))
			if len(cards) != 1 || len(cards[0].Fields) != 0 || len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
				t.Fatalf("execution policy would bypass approval: cards=%d %s", len(cards), resultText(out))
			}
		})
	}
	const baseRole = `"worker":{"allow_exec":["tag:write"]}`
	cards, out = answerCards(t, s, true, settings("set", "tool_policy", `{"version":1,"roles":{`+baseRole+`}}`))
	if len(cards) != 1 || out.IsError {
		t.Fatalf("approve the base role policy: cards=%d %s", len(cards), resultText(out))
	}
	withBase := strings.Replace(bundle, `"roles":{`, `"roles":{`+baseRole+`,`, 1)
	before = len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
	cards, out = answerCards(t, s, false, settings("set", "lego_bundle", withBase))
	if len(cards) != 1 || len(cards[0].Fields) != 0 || len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
		t.Fatalf("an inherited execution policy would bypass approval: cards=%d %s", len(cards), resultText(out))
	}
	taint(t, s, "server", "conv1")
	before = len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover))
	cards, out = answerCards(t, s, false, settings("set", "lego_bundle", bundle))
	oneUntrustedCard(t, cards, "Studio")
	toldWhy(t, out, "persona_settings", "the owner declined it")
	if row, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, "demo"); err != nil || row.Approved() {
		t.Fatalf("the declined tainted write approved a source: %t (%v)", row.Approved(), err)
	}
	cards, out = answerCards(t, s, false, probe)
	if len(cards) != 0 || !out.IsError || resultText(out) != "owner_turn_required" ||
		len(devices.callsTo("example-node", nodeproto.MCPSourceDiscover)) != before {
		t.Fatalf("tainted probe: cards=%d %s", len(cards), resultText(out))
	}
}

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

// A lego_bundle is checked whole, asks with one card, and is made whole or not at all; one that only narrows asks none,
// and its revert_token takes it back the same way.
func TestLegoBundleIsOneCardMadeWholeOrNotAtAll(t *testing.T) {
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	f.mu.Lock()
	f.hello.Locale = "en"
	f.mu.Unlock()
	ctx := t.Context()
	s.models.secret = secretkey.NewWithFallback(filepath.Join(t.TempDir(), "secret.key"))
	var sent atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Store(r.Header.Get("Authorization"))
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
			result = `{"tools":[{"name":"get-item","description":"Read a demo item","inputSchema":{"type":"object"}}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(s.mcpSources.Close)
	settings := func(args string) proto.ToolResult {
		return s.mcpCall(ctx, "server", "conv1", "persona_settings", json.RawMessage(args), true)
	}
	bundle := func(value string, dryRun bool) proto.ToolResult {
		return settings(fmt.Sprintf(`{"action":"set","key":"lego_bundle","dry_run":%t,"value":%s}`, dryRun, value))
	}
	hook := `{"id":"record-reviews","event":"TaskReviewed","mode":"observe","handler":{"type":"http","url":"https://audit.example.com/reviews"}}`
	value := fmt.Sprintf(`{"mcp_sources":{"id":"demo","transport":"streamable-http","url":%q,"secret_headers":["Authorization"]},`+
		`"tool_policy":{"version":1,"roles":{"reviewer":{"extends":"worker","allow":["source:demo"]}}},"hooks":%s}`, upstream.URL, hook)
	rows := func() string {
		t.Helper()
		var out []string
		for _, kind := range []string{managerstore.BrickSource, managerstore.BrickPolicy, managerstore.BrickHook} {
			list, err := database.ExtensionBricks(ctx, kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range list {
				out = append(out, fmt.Sprintf("%s/%s live=%t waiting=%t", b.Kind, b.ID, b.Body != "" && b.Approved(), b.PendingCardID != ""))
			}
		}
		return strings.Join(out, ", ")
	}

	// A dry run writes nothing, raises nothing and calls nobody.
	dry := bundle(value, true)
	for _, want := range []string{`"valid":true`, `"requires_approval":true`, `"mcp_sources":{`, `"reviewer"`, `"why":"posts_to_a_url"`} {
		if dry.IsError || !strings.Contains(dry.Content[0].Text, want) {
			t.Fatalf("dry run lacks %s: %+v", want, dry)
		}
	}
	if rows() != "" || len(s.pendingInteractions()) != 0 || sent.Load() != nil {
		t.Fatalf("a dry run did something: %q %v", rows(), sent.Load())
	}
	// ask raises the bundle's card and hands it to the caller to answer; the call's answer follows.
	ask := func(call func() proto.ToolResult) (proto.Interaction, <-chan proto.ToolResult) {
		t.Helper()
		done := make(chan proto.ToolResult, 1)
		go func() { done <- call() }()
		waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 || len(done) == 1 })
		if len(done) == 1 {
			t.Fatalf("no card: %+v", <-done)
		}
		return s.pendingInteractions()[0], done
	}
	answer := func(ix proto.Interaction, allow bool) {
		t.Helper()
		r := proto.Resolution{Allow: &allow}
		if allow && len(ix.Fields) > 0 {
			r.Values = map[string]string{"demo.header.Authorization": "Bearer demo-token"}
		}
		if err := s.resolveApproved(devicewire.WithOwnerAnswer(ctx), ix.ID, r, nil); err != nil {
			t.Fatal(err)
		}
	}
	ix, done := ask(func() proto.ToolResult { return bundle(value, false) })
	for _, want := range []string{"MCP sources:", "MCP source demo", "after discovery: reviewer (a role of Worker Agents)",
		"reviewer (a role of Worker Agents): also reaches tools added later", "record-reviews", "https://audit.example.com/reviews"} {
		if !strings.Contains(ix.Summary, want) {
			t.Errorf("card lacks %q:\n%s", want, ix.Summary)
		}
	}
	if n := strings.Count(ix.Summary, "Bundle "); n != 1 || strings.Contains(ix.Summary, "assistant-tool_policy.") ||
		ix.ToolName != approvalops.LauncherTool || !ix.Private || len(ix.Fields) != 1 || !ix.Fields[0].Secret {
		t.Errorf("card: %s %v %+v\n%s", ix.ToolName, ix.Private, ix.Fields, ix.Summary)
	}
	if got := rows(); got != "source/demo live=false waiting=true, policy/roles live=false waiting=true, hook/record-reviews live=false waiting=true" {
		t.Fatalf("staged: %s", got)
	}
	answer(ix, false)
	if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, "nothing of the bundle changed") {
		t.Fatalf("declined: %+v", res)
	}
	waitFor(t, "the declined bundle to go", func() bool { return rows() == "" })

	// A candidate changed after the card was made fails the whole bundle.
	ix, done = ask(func() proto.ToolResult { return bundle(value, false) })
	if _, err := database.Exec(ctx, `UPDATE extension_bricks SET pending_body = '{"version":1,"roles":{}}' WHERE kind = 'policy'`); err != nil {
		t.Fatal(err)
	}
	answer(ix, true)
	if res := <-done; !strings.Contains(res.Content[0].Text, "Nothing was applied") {
		t.Fatalf("a tampered bundle: %+v", res)
	}
	waitFor(t, "the stale bundle to go", func() bool { return rows() == "" })

	ix, done = ask(func() proto.ToolResult { return bundle(value, false) })
	answer(ix, true)
	res := <-done
	if res.IsError || !strings.Contains(res.Content[0].Text, "The owner allowed it.") || !strings.Contains(res.Content[0].Text, `"revert_token":"lb1.`) {
		t.Fatalf("allowed: %+v", res)
	}
	if got := rows(); got != "source/demo live=true waiting=false, policy/roles live=true waiting=false, hook/record-reviews live=true waiting=false" {
		t.Fatalf("made: %s", got)
	}
	source, _, err := database.ExtensionBrick(ctx, managerstore.BrickSource, "demo")
	if err != nil || !strings.Contains(source.ToolCatalog, "demo_get_item") || source.SealedHeaders == "" ||
		strings.Contains(source.SealedHeaders, "demo-token") || sent.Load() != "Bearer demo-token" {
		t.Fatalf("source: %+v %v, sent %v", source, err, sent.Load())
	}
	rules, err := s.hookRules.Rules()
	if err != nil || len(rules) != 1 || rules[0].Rule.ID != "record-reviews" {
		t.Fatalf("hooks in force: %+v %v", rules, err)
	}
	if policy, _, err := s.ownerPolicy(ctx); err != nil || policy.Derived("reviewer") == nil {
		t.Fatalf("policy in force: %v", err)
	}

	// Narrowing all three asks nothing and is made at once, with one way back.
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "conv1"},
		ClientMsgID: "narrow", Text: "Disable the review hook and remove the demo source"})
	s.turnStartedObserved(ctx, SessionRef{MachineID: "server", SessionID: "conv1"}, true, time.Now())
	disabled := strings.TrimSuffix(hook, "}") + `,"enabled":false}`
	narrow := `{"mcp_sources":{"version":1,"sources":[]},"tool_policy":{"version":1,"roles":{}},"hooks":` + disabled + `}`
	res = answerOrNoCard(t, s, func() proto.ToolResult { return bundle(narrow, false) })
	var made struct {
		Saved  bool   `json:"saved"`
		Revert string `json:"revert_token"`
	}
	text := res.Content[0].Text
	if res.IsError || json.Unmarshal([]byte(text[strings.Index(text, "{"):]), &made) != nil || !made.Saved || made.Revert == "" {
		t.Fatalf("narrowing: %+v", res)
	}
	if got := rows(); got != "source/demo live=false waiting=false, policy/roles live=true waiting=false, hook/record-reviews live=true waiting=false" {
		t.Fatalf("narrowed: %s", got)
	}
	if rules, _ := s.hookRules.Rules(); len(rules) != 1 || !rules[0].Rule.Off() {
		t.Fatalf("the narrowed hook: %+v", rules)
	}
	// The way back widens, so it waits on one card again, secrets and all.
	ix, done = ask(func() proto.ToolResult { return settings(`{"action":"revert","value":"` + made.Revert + `"}`) })
	answer(ix, true)
	if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, "The owner allowed it.") {
		t.Fatalf("revert: %+v", res)
	}
	source, _, err = database.ExtensionBrick(ctx, managerstore.BrickSource, "demo")
	if policy, _, perr := s.ownerPolicy(ctx); err != nil || perr != nil || !source.Approved() || source.Body == "" || policy.Derived("reviewer") == nil {
		t.Fatalf("reverted: %+v %v %v", source, err, perr)
	}
	if rules, _ := s.hookRules.Rules(); len(rules) != 1 || rules[0].Rule.Off() {
		t.Fatalf("the reverted hook: %+v", rules)
	}

	// A part that only narrows waits with the part that widens: nothing is made before the owner answers.
	deny := `{"id":"no-push","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"git push"},"handler":{"type":"declarative","action":"deny","reason":"not today"}}`
	mixed := `{"mcp_sources":{"version":1,"sources":[]},"tool_policy":{"version":1,"roles":{"worker":{"allow":["todo_create"]}}},"hooks":` + deny + `}`
	before := rows()
	ix, done = ask(func() proto.ToolResult { return bundle(mixed, false) })
	for _, want := range []string{"Remove MCP source demo and its tools.", "Worker Agents: may now use todo_create.", "no-push"} {
		if !strings.Contains(ix.Summary, want) {
			t.Errorf("card lacks %q:\n%s", want, ix.Summary)
		}
	}
	if rules, _ := s.hookRules.Rules(); len(rules) != 1 || ix.ToolName != "persona_settings" || len(ix.Fields) != 0 {
		t.Fatalf("before the answer: %d rules, card %s %+v", len(rules), ix.ToolName, ix.Fields)
	}
	if source, _, _ := database.ExtensionBrick(ctx, managerstore.BrickSource, "demo"); source.Body == "" {
		t.Fatal("the source went before the owner answered")
	}
	answer(ix, true)
	if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, `"removed":["demo"]`) {
		t.Fatalf("mixed: %+v", res)
	}
	source, _, err = database.ExtensionBrick(ctx, managerstore.BrickSource, "demo")
	rules, _ = s.hookRules.Rules()
	if policy, _, perr := s.ownerPolicy(ctx); err != nil || perr != nil || source.Body != "" || len(rules) != 2 ||
		policy.For(sessioncap.KindWorker) == nil || policy.Derived("reviewer") != nil || rows() == before {
		t.Fatalf("mixed made: %+v %v, %d rules", source, err, len(rules))
	}

	before = rows()
	for name, tc := range map[string]struct{ value, want, never string }{
		"a source that is not there": {`{"tool_policy":{"version":1,"roles":{"rv":{"extends":"worker","allow":["source:ghost"]}}}}`,
			`"path":"$.tool_policy.roles.rv.allow[0]"`, ""},
		"a removed source still named": {`{"mcp_sources":{"version":1,"sources":[]},"tool_policy":{"version":1,"roles":{"reviewer":{"extends":"worker","allow":["source:demo"]}}}}`,
			`"path":"$.tool_policy.roles.reviewer.allow[0]"`, ""},
		"faults in every part": {`{"tool_policy":{"version":1,"roles":{"x":{}}},"hooks":{"version":1,"hooks":[{"id":"ok","event":"Nope","handler":{"type":"declarative","action":"deny"}}]},"mcp_sources":{"id":"Bad"}}`,
			`"path":"$.hooks.hooks[0]"`, ""},
		"a secret in an argument": {`{"mcp_sources":{"id":"leak","transport":"stdio","command":["/bin/leak","--token=sk-demo-000000000000"]}}`,
			`"path":"$.mcp_sources"`, "sk-demo"},
		"a secret program": {`{"hooks":{"id":"run","event":"TurnEnd","handler":{"type":"command","command":["./sk-demo-000000000000"]}}}`,
			`"path":"$.hooks"`, "sk-demo"},
		"a misspelled part": {`{"tool_polciy":{"version":1,"roles":{}}}`, `tool_polciy`, ""},
		"no part":           {`{}`, "names no part", ""},
	} {
		for _, dryRun := range []bool{true, false} {
			res := bundle(tc.value, dryRun)
			text := res.Content[0].Text
			if res.IsError == dryRun || !strings.Contains(text, `"valid":false`) || !strings.Contains(text, tc.want) ||
				tc.never != "" && strings.Contains(text, tc.never) {
				t.Errorf("%s (dry run %t): %+v", name, dryRun, res)
			}
		}
	}
	if rows() != before || len(s.pendingInteractions()) != 0 {
		t.Fatalf("a refused bundle changed something: %s", rows())
	}
	if res := settings(`{"action":"set","key":"lego_bundle","dryrun":true,"value":` + narrow + `}`); !res.IsError || rows() != before {
		t.Fatalf("a misspelled dry_run wrote: %+v", res)
	}
}

func TestSharedChatBrokerIgnoresSavedGrant(t *testing.T) {
	r := newRoomFixture(t)
	call := mcpsources.Call{Machine: "server", Session: r.open(), Name: "example_read", ApprovalKey: "mcp:example:read"}
	if err := r.db.AllowAlways(t.Context(), call.Session, call.Name, []string{call.ApprovalKey}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.s.confirmMCPSource(t.Context(), call) }()
	waitFor(t, "broker decision", func() bool { return len(done) > 0 || len(r.s.pendingInteractions()) > 0 })
	if len(done) > 0 {
		t.Fatalf("broker skipped confirmation: %v", <-done)
	}
	card := r.s.pendingInteractions()[0]
	if err := r.s.resolve(card.ID, proto.Resolution{Allow: new(false)}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || honored(card) != "false" || len(card.AlwaysKeys) != 0 {
		t.Fatalf("card = %+v, denied = %v", card, err)
	}
}
