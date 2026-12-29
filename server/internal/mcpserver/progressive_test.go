package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/peera2a"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func progressiveRequestOf(args string) request {
	return request{Method: "tools/call", Params: json.RawMessage(`{"name":"persona_call","arguments":` + args + `}`)}
}

func progressiveText(t *testing.T, c *progressiveCatalog, ctx context.Context, args string) (string, bool) {
	t.Helper()
	res, err := c.handle(ctx, "test", progressiveRequestOf(args))
	if err != nil {
		t.Fatal(err)
	}
	result := res.(map[string]any)
	return result["content"].([]map[string]any)[0]["text"].(string), result["isError"].(bool)
}

func progressiveList(t *testing.T, c *progressiveCatalog, ctx context.Context) []declaration {
	t.Helper()
	res, err := c.handle(ctx, "test", listRequest())
	if err != nil {
		t.Fatal(err)
	}
	return res.(map[string]any)["tools"].([]declaration)
}

func TestFormatDeferredEntriesGroupingAndCap(t *testing.T) {
	t.Parallel()
	deferred := []string{"task_plan", "a2a_send", "a2a_read", "inspect", "a2a_read"}
	for i := range 36 {
		deferred = append(deferred, fmt.Sprintf("android_action_%02d", i))
	}
	overflow := []string{"a2a_send", "a2a_create"}
	want := []string{"a2a_{create,read,send}", "android_* (36)", "inspect", "task_plan"}
	if got := formatDeferredEntries(deferred, overflow); !slices.Equal(got, want) {
		t.Fatalf("grouped: %v, want %v", got, want)
	}
	slices.Reverse(deferred)
	slices.Reverse(overflow)
	if got := formatDeferredEntries(deferred, overflow); !slices.Equal(got, want) {
		t.Fatalf("reordered: %v, want %v", got, want)
	}

	// One fold suffices. Fold by net savings and keep the exact names in the overflow group.
	pad := strings.Repeat("p", 335)
	deferred = []string{"a_first_action", "a_second_action", "b_first_operation_name", "b_second_operation_name",
		"z_second_overflowing_action", pad}
	overflow = []string{"z_first_overflowing_action"}
	want = []string{"a_{first_action,second_action}", "b_* (2)", pad, "z_{first_overflowing_action,second_overflowing_action}"}
	if got := formatDeferredEntries(deferred, overflow); !slices.Equal(got, want) || len(strings.Join(got, ", ")) > maxDeferredHintBytes {
		t.Fatalf("folded: %v, want %v", got, want)
	}

	for _, sources := range []int{15, 40} {
		var names []string
		for i := range sources {
			for j := range 7 {
				names = append(names, fmt.Sprintf("plugin%02d_action_%02d", i, j))
			}
		}
		got := formatDeferredEntries(names, []string{"zzz_overflow"})
		if n := len(strings.Join(got, ", ")); n > maxDeferredHintBytes {
			t.Fatalf("%d sources: %d hint bytes", sources, n)
		}
		if sources == 15 && (len(got) != 16 || got[len(got)-1] != "zzz_overflow") {
			t.Fatalf("15 sources should fit in order: %v", got)
		}
		if sources == 40 && (got[0] != "zzz_overflow" || got[len(got)-1] != fmt.Sprintf("+%d more", sources+2-len(got))) {
			t.Fatalf("40 sources should keep overflow first and count omitted entries: %v", got)
		}
	}
	want = []string{"+2 more"}
	if got := formatDeferredEntries([]string{strings.Repeat("a", 455), "zzzz"}, nil); !slices.Equal(got, want) {
		t.Fatalf("truncation must leave room for the omission count: %v", got)
	}
}

func TestPersonaCallLoadsToolsForOnlyTheCurrentConnection(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1") // An older node has no verified role field.
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	t.Chdir(t.TempDir())
	ctx := t.Context()
	tools := []proto.Tool{
		{Name: "todo_get", Description: "Read a to-do.", WorkGuideTool: true, CoreRank: 1}, // From an older Manager.
		{Name: "todo_list", Description: "List to-dos.", DeferLoading: true},
		{Name: "another", Description: "Another operation."},
	}
	fakeNode(t, func(int) ([]byte, error) { return json.Marshal(proto.MCPToolsSnapshot{Tools: tools}) })
	notifications := 0
	c := progressiveCatalog{notify: func() { notifications++ }}
	var other progressiveCatalog
	if got := toolNames(progressiveList(t, &c, ctx)); !reflect.DeepEqual(got, []string{"todo_get", "another", "persona_call"}) {
		t.Fatalf("when the guide is missing: %v", got)
	}
	for _, dir := range []string{".claude", ".agents"} {
		if err := assistantskills.Sync(filepath.Join(dir, "skills"), t.TempDir(), assistantskills.Selection{}, t.Logf); err != nil {
			t.Fatal(err)
		}
	}
	initial := progressiveList(t, &c, ctx)
	if got := toolNames(initial); !reflect.DeepEqual(got, []string{"todo_get", "another", "persona_call"}) {
		t.Fatalf("with the guide installed: %v", got)
	}
	out, failed := progressiveText(t, &c, ctx, `{"load":["todo_get","todo_list","not_a_tool","todo_list"]}`)
	var loaded struct {
		Tools   []declaration `json:"tools"`
		Call    string        `json:"call"`
		Unknown []string      `json:"unknown"`
	}
	if failed || json.Unmarshal([]byte(out), &loaded) != nil || len(loaded.Tools) != 2 ||
		loaded.Tools[0].Name != "todo_get" || loaded.Tools[1].Name != "todo_list" ||
		!strings.Contains(loaded.Call, `persona_call {"name":"<tool>","arguments":{...}}`) ||
		!slices.Equal(loaded.Unknown, []string{"not_a_tool"}) || notifications != 1 {
		t.Fatalf("load = %q (failed %v), notifications = %d", out, failed, notifications)
	}
	selected := progressiveList(t, &c, ctx)
	if got := toolNames(selected); !reflect.DeepEqual(got, []string{"todo_get", "todo_list", "another", "persona_call"}) {
		t.Fatalf("selected list: %v", got)
	}
	if !selected[1].Meta["anthropic/alwaysLoad"] || !reflect.DeepEqual(progressiveList(t, &other, ctx), initial) {
		t.Fatal("loading did not reveal the schema on just the selecting connection")
	}
	if !reflect.DeepEqual(selected[len(selected)-1], initial[len(initial)-1]) {
		t.Fatal("loading changed the gateway declaration")
	}
	out, failed = progressiveText(t, &c, ctx, `{"query":"todo_"}`)
	if failed || strings.Count(out, `"loaded":true`) != 2 {
		t.Fatalf("loaded states: %q", out)
	}
	tools = tools[1:] // A policy or extension update takes a selected tool out of the catalog.
	if names := toolNames(progressiveList(t, &c, ctx)); !reflect.DeepEqual(names, []string{"todo_list", "another", "persona_call"}) {
		t.Fatalf("a revoked name remained selected in the catalog: %v", names)
	}
	tools[0].DeferLoading = false
	if got := toolNames(progressiveList(t, &c, ctx)); !reflect.DeepEqual(got, []string{"todo_list", "another"}) {
		t.Fatalf("full loading must leave just the original tools: %v", got)
	}
}

// A search with a word a tool does not have still finds it: the closest tools come first, and a tool with none of the
// words is left out.
func TestPersonaCallRanksPartialMatches(t *testing.T) {
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{
			{Name: "todo_get", Description: "Read a to-do.", DeferLoading: true},
			{Name: "interaction_answer", Description: "Answer an assigned Agent question.", DeferLoading: true},
			{Name: "notice_send", Description: "Escalate an interaction to someone.", DeferLoading: true},
			{Name: "ask_escalate", Description: "Pass a supervised task's pending cards up with your recommendation.", DeferLoading: true},
		}})
	})
	var c progressiveCatalog
	for query, want := range map[string][]string{
		"escalate interaction": {"notice_send", "interaction_answer", "ask_escalate"}, // both words, then a name's
		"ask_escalate cards":   {"ask_escalate"},
		"Escalate nowhere":     {"ask_escalate", "notice_send"},
		"nowhere":              {},
	} {
		out, failed := progressiveText(t, &c, t.Context(), `{"query":"`+query+`"}`)
		var page struct {
			Tools []struct{ Name string } `json:"tools"`
		}
		if err := json.Unmarshal([]byte(out), &page); failed || err != nil {
			t.Fatalf("%s: %q %v", query, out, err)
		}
		got := []string{}
		for _, tool := range page.Tools {
			got = append(got, tool.Name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
}

func TestPersonaCallNotifiesTheClientWhenAToolIsLoaded(t *testing.T) {
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{
			{Name: "record_get", DeferLoading: true},
		}})
	})
	client, server := net.Pipe()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- Serve(t.Context(), "test", server, server)
	}()
	t.Cleanup(func() {
		client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	req := progressiveRequestOf(`{"load":["record_get"]}`)
	req.JSONRPC, req.ID = "2.0", json.RawMessage(`1`)
	if err := json.NewEncoder(client).Encode(req); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(client)
	var update notification
	if err := dec.Decode(&update); err != nil || update.Method != "notifications/tools/list_changed" {
		t.Fatalf("load notification: %+v (%v)", update, err)
	}
	var reply response
	if err := dec.Decode(&reply); err != nil || reply.Error != nil || string(reply.ID) != "1" {
		t.Fatalf("load response: %+v (%v)", reply, err)
	}
}

func TestPersonaCallSearchesTheAuthorizedCatalogAndPaginatesMatches(t *testing.T) {
	tools := []proto.Tool{{Name: "persona_call", Description: "An older manager's duplicate."}}
	for i := range 200 {
		tools = append(tools, proto.Tool{Name: fmt.Sprintf("record_%03d", i), Description: "Read a record. Secondary keyword.", DeferLoading: i > 0})
	}
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: tools})
	})
	ctx := t.Context()
	var c progressiveCatalog
	first, failed := progressiveText(t, &c, ctx, `{"query":"READ record_"}`)
	var page struct {
		NextCursor string `json:"next_cursor"`
	}
	if failed || json.Unmarshal([]byte(first), &page) != nil || page.NextCursor == "" ||
		!strings.Contains(first, `"name":"record_000","summary":"Read a record.","loaded":true`) ||
		!strings.Contains(first, `"name":"record_001","summary":"Read a record.","loaded":false`) {
		t.Fatalf("first page: %q", first)
	}
	last, failed := progressiveText(t, &c, ctx, `{"query":"READ record_","cursor":"199"}`)
	if failed || last != `{"tools":[{"name":"record_199","summary":"Read a record.","loaded":false}]}` {
		t.Fatalf("filtered last page: %q", last)
	}
	empty, failed := progressiveText(t, &c, ctx, `{"query":"secondary"}`)
	if failed || !strings.HasPrefix(empty, `{"tools":[],"available":["record_000",`) {
		t.Fatalf("search must use just the first sentence: %q", empty)
	}
	for _, args := range []string{`{"cursor":"-1"}`, `{"query":"secondary","cursor":"1"}`, `{"name":"persona_call"}`, `{"name":"unknown","arguments":{}}`} {
		if out, failed := progressiveText(t, &c, ctx, args); !failed {
			t.Fatalf("accepted %s: %s", args, out)
		}
	}
	for _, args := range []string{`{"extra":true}`, `{"name":"unknown","describe":true}`, `{"name":"record_000","arguments":[]}`, `{"load":["record_000"],"query":"record"}`} {
		if _, err := c.handle(ctx, "test", progressiveRequestOf(args)); err == nil || err.Code != -32602 {
			t.Fatalf("accepted invalid request %s: %v", args, err)
		}
	}
	if _, err := c.handle(ctx, "test", progressiveRequestOf(`{"name":"record_000","describe":true}`)); err == nil || err.Code != -32602 || !strings.Contains(err.Message, `tool_info {"name":"record_000"}`) {
		t.Fatalf("describe should direct to tool_info, got: %+v", err)
	}
}

func TestPersonaCallEmptyArgsListsPureNamesUpTo8KB(t *testing.T) {
	for _, count := range []int{48, 84, 250, 700} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			tools := []proto.Tool{{Name: "persona_call", Description: "An older manager's duplicate."}}
			var want []string
			for i := range count {
				name := fmt.Sprintf("record_extension_action_%03d", i)
				want = append(want, name)
				tools = append(tools, proto.Tool{Name: name, Description: "Read one record from the catalog.", DeferLoading: i > 0})
			}
			fakeNode(t, func(int) ([]byte, error) {
				return json.Marshal(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(true)})
			})
			var c progressiveCatalog
			out, failed := progressiveText(t, &c, t.Context(), `{}`)
			var page catalogPage
			if err := json.Unmarshal([]byte(out), &page); err != nil || failed || len(out) > catalogPageBytes ||
				page.Tools == nil || len(page.Tools) != 0 || page.NextCursor != "" {
				t.Fatalf("listing: %d bytes (failed %v, error %v), tools %d, cursor %q", len(out), failed, err, len(page.Tools), page.NextCursor)
			}
			if count == 700 {
				if page.Available != nil || !slices.Equal(page.Sources, []catalogSource{{"record", count}}) || page.Hint == "" {
					t.Fatalf("oversized listing did not fall back to sources: %v", page.Sources)
				}
			} else if !slices.Equal(page.Available, want) || page.Sources != nil || page.Hint != "" {
				t.Fatalf("listing returned %d names and sources %v, want all %d names", len(page.Available), page.Sources, count)
			}
			if out, failed := progressiveText(t, &c, t.Context(), `{"cursor":"0"}`); !failed || !strings.Contains(out, "Invalid tool catalog cursor.") {
				t.Fatalf("empty query accepted a cursor: %q", out)
			}
		})
	}
}

// A flat call puts the named tool's parameters beside name. Its refusal shows the shape that carries them, with the
// name the caller gave wherever it stood; another decoding error gets no such advice.
func TestPersonaCallShowsAFlatCallTheShapeToSend(t *testing.T) {
	const shape = `; the named tool's parameters go inside arguments: {"name":`
	var c progressiveCatalog
	for args, want := range map[string]string{
		`{"name":"agent_send","session_id":"example","text":"Go on"}`: `"session_id"` + shape + `"agent_send","arguments":{...}}`,
		`{"limit":8,"name":"todo_list"}`:                              `"limit"` + shape + `"todo_list","arguments":{...}}`,
		`{"session_id":"example","text":"Go on"}`:                     `"session_id"` + shape + `"<tool>","arguments":{...}}`,
	} {
		_, err := c.handle(t.Context(), "test", progressiveRequestOf(args))
		if err == nil || err.Code != -32602 || err.Message != "json: unknown field "+want {
			t.Errorf("%s: %+v", args, err)
		}
	}
	if _, err := c.handle(t.Context(), "test", progressiveRequestOf(`{"name":5}`)); err == nil || strings.Contains(err.Message, "arguments") {
		t.Errorf("a wrong type was answered as a flat call: %+v", err)
	}
}

func TestAgyPersonaCallUsesVerifiedRoleAndForwardsTheInnerTool(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "0")
	t.Setenv("PERSONA_SESSION_ID", "agy-example")
	ctx := context.WithValue(t.Context(), agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
	tools := []proto.Tool{
		{Name: "record_update", Description: "Update a record.", InputSchema: json.RawMessage(`{"type":"object","required":["id"]}`), DeferLoading: true},
		{Name: "record_get", Description: "Read a record.", CoreRank: 2},
		{Name: "chat_api", Description: "Read a chat.", Shell: []string{"chat", "scripts/chat.sh"}},
	}
	saved := dialNode
	t.Cleanup(func() { dialNode = saved })
	var forwarded map[string]any
	dialNode = func(ctx context.Context, req any) ([]byte, error) {
		wire := req.(map[string]any)
		if wire["assistant"] != false || wire["session_tool_ticket"] != "test-ticket" {
			t.Fatalf("expected the verified ticket with no assistant hint: %v", wire)
		}
		if wire["kind"] == "mcp.tools" {
			return json.Marshal(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(true)})
		}
		forwarded = wire
		if mcpWaitFrom(ctx) == nil {
			t.Fatal("the inner call lost its progress context")
		}
		return json.Marshal(proto.TextResult("manager refused the call", true))
	}
	c := progressiveCatalog{notify: func() { t.Fatal("Antigravity cannot load declarations mid-turn") }}
	list := progressiveList(t, &c, ctx)
	if got := toolNames(list); !reflect.DeepEqual(got, []string{"chat_api", "record_get", "persona_call"}) {
		t.Fatalf("expected a ranked assistant catalog: %v", got)
	}
	out, failed := progressiveText(t, &c, ctx, `{"load":["record_update","chat_api","missing"]}`)
	if failed || !strings.Contains(out, `"required":["id"]`) || !strings.Contains(out, `"name":"chat_api"`) ||
		!strings.Contains(out, `"unknown":["missing"]`) || strings.Contains(out, "_meta") ||
		!reflect.DeepEqual(list, progressiveList(t, &c, ctx)) {
		t.Fatalf("full definitions without a declaration change: %q", out)
	}
	if _, err := c.handle(ctx, "test", progressiveRequestOf(`{"name":"record_update","describe":true}`)); err == nil || err.Code != -32602 || !strings.Contains(err.Message, `tool_info {"name":"record_update"}`) {
		t.Fatalf("describe must be rejected with tool_info guidance: %+v", err)
	}
	if forwarded != nil {
		t.Fatal("a catalog operation reached mcp.call")
	}
	const arguments = `{"id":"example","checks":[{"name":"example","enabled":false}]}`
	out, failed = progressiveText(t, &c, withMCPWait(ctx), `{"name":"record_update","arguments":`+arguments+`}`)
	if !failed || out != "manager refused the call" || forwarded["name"] != "record_update" ||
		forwarded["session_id"] != "agy-example" || forwarded["wait_updates"] != true ||
		string(forwarded["args"].(json.RawMessage)) != arguments {
		t.Fatalf("inner operation = %v, result = %q", forwarded, out)
	}
}

func TestPersonaCallPreservesFreeMapKeys(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "0")
	t.Setenv("PERSONA_SESSION_ID", "agy-example")
	ctx := context.WithValue(t.Context(), agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
	saved := dialNode
	t.Cleanup(func() { dialNode = saved })
	var forwarded json.RawMessage
	dialNode = func(_ context.Context, req any) ([]byte, error) {
		wire := req.(map[string]any)
		if wire["kind"] == "mcp.tools" {
			return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{
				{Name: "interaction_answer", DeferLoading: true},
			}})
		}
		forwarded = wire["args"].(json.RawMessage)
		return json.Marshal(proto.TextResult("ok", false))
	}
	for _, key := range []string{"1", "#1", `"1"`, `"#1"`, "指定键有54字符，需要缩短吗？", "qty"} {
		arguments, _ := json.Marshal(map[string]any{"interaction_id": "ix_example", "session_id": "agent-example",
			"answers": map[string]string{key: "A"}})
		input, _ := json.Marshal(map[string]any{"name": "interaction_answer", "arguments": json.RawMessage(arguments)})
		var c progressiveCatalog
		out, failed := progressiveText(t, &c, ctx, string(input))
		if failed || out != "ok" || string(forwarded) != string(arguments) {
			t.Fatalf("key=%q: arguments changed: %s → %s (%q, failed=%v)", key, arguments, forwarded, out, failed)
		}
	}
}

func TestPersonaCallRequiresAnEligibleCatalog(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1")
	for _, tc := range []struct {
		name      string
		assistant bool
		guest     string
		deferred  bool
	}{
		{name: "worker without deferred tools", assistant: false, deferred: false},
		{name: "guest", assistant: true, guest: "1", deferred: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PERSONA_GUEST", tc.guest)
			fakeNode(t, func(int) ([]byte, error) {
				return json.Marshal(proto.MCPToolsSnapshot{Assistant: &tc.assistant, Tools: []proto.Tool{
					{Name: "record_get", DeferLoading: tc.deferred},
				}})
			})
			var c progressiveCatalog
			for _, ctx := range []context.Context{t.Context(), context.WithValue(t.Context(), agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })} {
				if got := toolNames(progressiveList(t, &c, ctx)); !reflect.DeepEqual(got, []string{"record_get"}) {
					t.Fatalf("restricted catalog: %v", got)
				}
				if out, failed := progressiveText(t, &c, ctx, `{"name":"record_get"}`); !failed {
					t.Fatalf("guessed gateway call: %s", out)
				}
			}
		})
	}
}

func TestPersonaCallLoadSkipsRedundantListChangedNotification(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1")
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	t.Chdir(t.TempDir())
	ctx := t.Context()
	tools := []proto.Tool{
		{Name: "eager_tool", Description: "Already declared."},
		{Name: "lazy_tool", Description: "Deferred.", DeferLoading: true},
	}
	fakeNode(t, func(int) ([]byte, error) { return json.Marshal(proto.MCPToolsSnapshot{Tools: tools}) })
	notifications := 0
	c := progressiveCatalog{notify: func() { notifications++ }}

	// Loading an already-eager tool does not alter declarations and must not emit list_changed.
	if _, failed := progressiveText(t, &c, ctx, `{"load":["eager_tool"]}`); failed || notifications != 0 {
		t.Fatalf("loading eager tool emitted %d notifications (failed=%v)", notifications, failed)
	}
	// First load of a deferred tool notifies once.
	if _, failed := progressiveText(t, &c, ctx, `{"load":["lazy_tool"]}`); failed || notifications != 1 {
		t.Fatalf("first deferred load emitted %d notifications (failed=%v)", notifications, failed)
	}
	// Repeating load for the already-selected deferred tool must not emit a duplicate notification.
	if _, failed := progressiveText(t, &c, ctx, `{"load":["lazy_tool"]}`); failed || notifications != 1 {
		t.Fatalf("repeated deferred load emitted %d notifications (failed=%v)", notifications, failed)
	}
}

type launcherFixture struct{ models.Store }

func (launcherFixture) Setting(_ context.Context, _ string, out any) (bool, error) {
	*out.(*[]models.StoredLauncher) = []models.StoredLauncher{{Name: "sample"}}
	return true, nil
}

func (launcherFixture) Call(_ context.Context, method string, params, out any) error {
	if method != proto.MethodRuntimeInputPermission || params.(proto.SessionEchoParams).SessionID != "physical" {
		return fmt.Errorf("unexpected input query: %s", method)
	}
	out.(*proto.RuntimeInputPermission).Mode = proto.ModeDefault
	return nil
}

func TestAgyPersonaCallBindsLauncherSettingsToTheNativeInput(t *testing.T) {
	t.Setenv("PERSONA_SESSION_ID", "physical")
	ctx := context.WithValue(t.Context(), agyGatewayKey{}, func() (string, error) { return "test-ticket", nil })
	var gateway progressiveCatalog
	fixture := launcherFixture{}
	d := models.New(models.Dependencies{Now: time.Now, Logf: t.Logf, Store: func() models.Store { return fixture }})
	var transcript json.RawMessage
	domain := settings.New(settings.Dependencies[struct{}]{Launchers: func(ctx context.Context, call assistantwire.ToolCall, args json.RawMessage) proto.ToolResult {
		items := []proto.Item{{Kind: proto.KindText, Role: "user", ClientMsgID: "input"}, {Kind: proto.KindToolUse, Role: "assistant", ToolUseID: "use", ToolName: "mcp__persona__persona_call", ToolInput: transcript}}
		proof := devicewire.SourcePermissionFrom(ctx)
		if call.SessionID != "main" || !peera2a.AppliedCall(items, "input", proof) {
			t.Fatal("native call did not match the verified settings operation")
		}
		return d.ManageLaunchers(ctx, call, args, models.LauncherControl{}, i18n.Default)
	}})
	saved := dialNode
	t.Cleanup(func() { dialNode = saved })
	dialNode = func(ctx context.Context, req any) ([]byte, error) {
		wire := req.(map[string]any)
		if wire["session_tool_ticket"] != "test-ticket" {
			t.Fatal("lost ticket")
		}
		if wire["kind"] == "mcp.tools" {
			return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{{Name: "persona_settings", DeferLoading: true}}})
		}
		if wire["name"] != "persona_settings" || wire["source_permission"] != nil {
			t.Fatal("unexpected proxy envelope or caller-supplied permission")
		}
		wire["source_permission"] = sessiontools.ObserveInput(ctx, fixture, "runner", wire["session_id"].(string), wire["name"].(string), wire["args"].(json.RawMessage), time.Now)
		raw, err := json.Marshal(wire)
		if err != nil {
			return nil, err
		}
		var call toolreg.NodeCall
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		call.Rebind("main")
		ctx = devicewire.WithSourcePermission(ctx, call.SourcePermission)
		return json.Marshal(domain.Tool(ctx, assistantwire.ToolCall{Name: call.Name, SessionID: call.SessionID}, call.Args))
	}
	transcript = json.RawMessage(`{"name":"persona_settings","arguments":{"action":"add","key":"launchers","value":{"name":"sample","model":"example < test","base_url":"https://example.com"}}}`)
	if text, failed := progressiveText(t, &gateway, ctx, string(transcript)); !failed || text != "launcher_name_taken" {
		t.Fatalf("expected duplicate check after proxy unwrap, got %q", text)
	}
	// Launcher settings still work through persona_call even without a source proof.
	res := d.ManageLaunchers(t.Context(), assistantwire.ToolCall{Name: "persona_settings", SessionID: "main"}, json.RawMessage(`{"action":"add","key":"launchers","value":{"name":"sample","model":"example","base_url":"https://example.com"}}`), models.LauncherControl{}, i18n.Default)
	if !res.IsError || res.Content[0].Text != "launcher_name_taken" {
		t.Fatalf("launcher settings without source proof: got %+v, want launcher_name_taken", res)
	}
}

// A search that matches nothing still names every tool the caller has, and only those, so the caller can load one.
func TestPersonaCallNamesTheRolesToolsWhenNothingMatches(t *testing.T) {
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Assistant: new(true), Tools: []proto.Tool{
			{Name: "todo_get", Description: "Read a to-do.", DeferLoading: true},
			{Name: "agent_send", Description: "Send text or assign a task.", DeferLoading: true},
		}})
	})
	var c progressiveCatalog
	out, failed := progressiveText(t, &c, t.Context(), `{"query":"zzz qqq"}`)
	if want := `{"tools":[],"available":["todo_get","agent_send"]}`; failed || out != want {
		t.Fatalf("no match: %q (failed %v), want %q", out, failed, want)
	}
	if out, failed = progressiveText(t, &c, t.Context(), `{"query":"todo"}`); failed || strings.Contains(out, "available") {
		t.Fatalf("a matching search named the whole role: %q", out)
	}
}

// Structured output sends the fields it does not use empty: an empty load is no load, not a second operation.
func TestPersonaCallReadsAnEmptyLoadAsNone(t *testing.T) {
	t.Setenv("PERSONA_ASSISTANT", "1")
	saved := dialNode
	t.Cleanup(func() { dialNode = saved })
	dialNode = func(_ context.Context, req any) ([]byte, error) {
		if req.(map[string]any)["kind"] == "mcp.call" {
			return json.Marshal(proto.TextResult("called:todo_list", false))
		}
		return json.Marshal(proto.MCPToolsSnapshot{Tools: []proto.Tool{{Name: "todo_list", Description: "List to-dos.", DeferLoading: true}}})
	}
	var c progressiveCatalog
	for _, args := range []string{`{"query":"todo","load":[]}`, `{"load":[]}`, `{"name":"todo_list","load":[],"arguments":{}}`} {
		if out, failed := progressiveText(t, &c, t.Context(), args); failed || !strings.Contains(out, "todo_list") {
			t.Errorf("%s: %q (failed %v)", args, out, failed)
		}
	}
}

func TestPersonaCallEmptyArgsFoldsAndroidTools(t *testing.T) {
	tools := []proto.Tool{
		{Name: "a2a_send", Description: "Send a message.", DeferLoading: true},
		{Name: "todo_list", Description: "List to-dos.", DeferLoading: true},
	}
	for i := range 36 {
		tools = append(tools, proto.Tool{Name: fmt.Sprintf("android_action_%02d", i), Description: "Control Android.", DeferLoading: true})
	}
	fakeNode(t, func(int) ([]byte, error) {
		return json.Marshal(proto.MCPToolsSnapshot{Tools: tools, Assistant: new(true)})
	})
	var c progressiveCatalog
	out, failed := progressiveText(t, &c, t.Context(), `{}`)
	var page catalogPage
	if failed || json.Unmarshal([]byte(out), &page) != nil {
		t.Fatalf("empty listing failed=%v out=%q", failed, out)
	}
	want := []string{"a2a_send", "todo_list", "android_* (36)"}
	if !slices.Equal(page.Available, want) {
		t.Fatalf("available = %v, want %v", page.Available, want)
	}
	// Searching for android still returns individual tools.
	search, failed := progressiveText(t, &c, t.Context(), `{"query":"android_action_00"}`)
	if failed || !strings.Contains(search, `"name":"android_action_00"`) {
		t.Fatalf("android search = %q (failed=%v)", search, failed)
	}
}
