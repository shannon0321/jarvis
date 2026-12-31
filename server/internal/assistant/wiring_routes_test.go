package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// wiringGet is the owner's GET of a wiring route, decoded into out; it fails the test if answering it called a computer.
func wiringGet(t *testing.T, s *Service, target string, out any) *httptest.ResponseRecorder {
	t.Helper()
	var calls []DeviceCall
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r = r.WithContext(context.WithValue(r.Context(), deviceCallsForTest{}, &calls))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", target, w.Code, w.Body)
	}
	if len(calls) != 0 {
		t.Fatalf("GET %s called computers: %+v", target, calls)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
	return w
}

func wiringTools(t *testing.T, s *Service, kind string) (assistantwire.Wiring, assistantwire.WiringRole) {
	t.Helper()
	var out assistantwire.Wiring
	w := wiringGet(t, s, "/api/v1/assistant/wiring?kind="+kind, &out)
	if w.Body.Len() > 16<<10 {
		t.Fatalf("%s: %d bytes", kind, w.Body.Len())
	}
	return out, out.Tools.Roles[0]
}

// The tools section over the real compiler: the floor of each kind, Persona's own source, and Antigravity's cap; the
// routes are the owner's and none calls a computer.
func TestWiringReadsTheRealCatalog(t *testing.T) {
	s, _, _ := policyMain(t)
	for kind, floor := range map[string][]string{
		"main":       {"persona_settings", "tool_info"},
		"supervisor": {"ask_escalate", "interaction_answer", "report_to_supervisor", "task_review", "tool_info"},
		"worker":     {"report_to_supervisor", "tool_info"},
		"guest":      {},
	} {
		out, role := wiringTools(t, s, kind)
		if !slices.Equal(out.Floor, floor) {
			t.Errorf("%s floor %v", kind, out.Floor)
		}
		if role.BudgetBytes != toolpriority.AgyDeclareBytes || role.BudgetKind != "agy_declarations" || role.TokenStatus != "unobserved" ||
			len(out.Tools.RoleOptions) != 6 {
			t.Errorf("%s: %+v", kind, role)
		}
	}
	out, role := wiringTools(t, s, "main")
	i := slices.IndexFunc(role.ServerSummaries, func(r assistantwire.WiringRow) bool { return r.ServerID == "persona" })
	if i < 0 {
		t.Fatalf("no Persona source: %+v", role.ServerSummaries)
	}
	persona := role.ServerSummaries[i]
	if persona.Eager == 0 || persona.Lazy == 0 || persona.Health != "ready" || persona.Transport != "builtin" || role.Launcher != "claude" ||
		role.EagerBytes <= persona.EagerBytes || role.BudgetApplies || *out.Alerts.OverflowRoles != 0 || out.List.Name != "sources" || out.StartedAt.IsZero() {
		t.Fatalf("persona: %+v %+v, role %+v", persona, persona.WiringSourceFacts, role)
	}
	for _, target := range []string{"/api/v1/assistant/wiring?section=hooks", "/api/v1/assistant/wiring?section=inbox",
		"/api/v1/assistant/wiring/trace", "/api/v1/assistant/wiring/bricks/" + persona.ID + "?include_lazy=1"} {
		var any map[string]any
		wiringGet(t, s, target, &any)
	}
	for _, role := range []string{roleExtension, "scoped", "answer"} {
		if w := serveAs(s, role, http.MethodGet, "/api/v1/assistant/wiring", ""); w.Code != http.StatusForbidden {
			t.Errorf("%s reads the wiring: %d", role, w.Code)
		}
	}
}

// What the owner's policy does shows as it is: a widening that waits on the card beside the revision in force, and each
// held call's answer in the trace.
func TestWiringShowsThePolicyAndItsAsks(t *testing.T) {
	s, _, tool := policyMain(t)
	ctx := t.Context()
	owner := devicewire.WithOwnerAnswer(ctx)
	answer := func(allow bool) {
		t.Helper()
		waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
		if err := s.resolveApproved(owner, s.pendingInteractions()[0].ID, proto.Resolution{Allow: &allow}, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the card gone", func() bool { return len(s.pendingInteractions()) == 0 })
	}
	policyReportOf(t, tool(setPolicy(`{"version":1,"roles":{"main":{"deny":["agent_archive"],"ask":["todo_list"]}}}`)))
	out, _ := wiringTools(t, s, "main")
	persona := out.Tools.Roles[0].ServerSummaries[0]
	if out.Policy.ActivationState != "active" || out.Policy.ActiveRevision != 1 || out.PolicyRevision != 1 || persona.Off != 1 ||
		persona.Ask != 1 || persona.Overrides == 0 {
		t.Fatalf("in force: %+v %+v", out.Policy, persona.WiringSourceFacts)
	}

	widened := make(chan proto.ToolResult, 1)
	go func() {
		widened <- tool(setPolicy(`{"version":1,"roles":{"main":{"ask":["todo_list"]}}}`))
	}()
	waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
	out, _ = wiringTools(t, s, "main")
	if out.Policy.ActivationState != "awaiting_approval" || out.Policy.ActiveRevision != 1 || out.Policy.PendingRevision != 2 ||
		*out.Alerts.AwaitingApproval != 1 {
		t.Fatalf("waiting: %+v %+v", out.Policy, out.Alerts)
	}
	answer(false)
	<-widened

	held := make(chan proto.ToolResult, 1)
	for _, allow := range []bool{false, true} {
		go func() { held <- s.mcpCall(ctx, "server", "conv1", "todo_list", json.RawMessage(`{}`), true) }()
		answer(allow)
		<-held
	}
	var trace assistantwire.WiringTrace
	wiringGet(t, s, "/api/v1/assistant/wiring/trace?domain=tool", &trace)
	if len(trace.Items) != 2 || trace.Items[0].Outcome != "allowed" || trace.Items[1].Outcome != "denied" ||
		trace.Items[0].SourceID != "todo_list" || trace.Items[0].Session != "conv1" || trace.Items[0].PolicyRevision != 1 ||
		!slices.Equal(trace.Coverage.Unobserved, []string{"computer_hooks", "passed_calls"}) {
		t.Fatalf("%+v", trace)
	}
	if raw, _ := json.Marshal(trace); strings.Contains(string(raw), "Demo") {
		t.Fatalf("a row carries arguments: %s", raw)
	}
}

// extensionRules stand in for the extensions' hooks.
type extensionRules struct{ calls int }

func (e *extensionRules) HookRules(context.Context, hookwire.Invocation) []hookwire.RuleConfig {
	return []hookwire.RuleConfig{{ID: "demo/confirm", Event: hookwire.PreToolCall},
		{ID: "demo/audit", Event: hookwire.PreToolCall}}
}

func (e *extensionRules) CallExtension(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	e.calls++
	return []byte(`{"action":"deny","reason":"no"}`), nil
}

// A pause holds back the manager's own hooks, the extensions' rules it pushes to computers and their calls; resuming
// brings them back.
func TestWiringPauseHoldsTheHooks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PERSONA_HOME", home)
	file := filepath.Join(home, "hooks", "wiring-test.json")
	if err := cmp.Or(os.Mkdir(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(`{"version":1,"hooks":[{"id":"review","event":"TaskReviewed","handler":{"type":"declarative","action":"deny","reason":"held"}},{"id":"file-github","event":"InboxReceived","match":{"sources":["github"]},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"archive":true}}}]}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	database := todoTestDB(t)
	s, _ := newQuietServiceOn(t, database)
	ctx := t.Context()
	// the Inbox's rules are asked on the ingest paths, past the hooks' usual way in
	filed := func(s *Service) bool {
		return s.consumers.Received(assistantwire.InboxEvent{ItemID: "demo", Version: "1", Source: "github"}, nil).GateRuleID != ""
	}
	refused := func() bool {
		return s.hooks(ctx).Check(ctx, hookwire.TaskReviewed, hookwire.SessionContext{}, map[string]any{}).Err() != nil
	}
	pause := func(target, id string, paused bool) {
		t.Helper()
		body, _ := json.Marshal(assistantwire.WiringPauseRequest{Target: target, ID: id, Paused: &paused})
		if w := serve(s, http.MethodPost, "/api/v1/assistant/wiring/pause", string(body)); w.Code != http.StatusOK {
			t.Fatalf("pause %s: %d %s", target, w.Code, w.Body)
		}
	}
	if !refused() || !filed(s) {
		t.Fatal("the file's hooks do not run")
	}
	pause("all_hooks", "", true)
	if refused() || filed(s) {
		t.Fatal("the brake did not hold the manager's hooks")
	}
	if again, _ := newQuietServiceOn(t, database); filed(again) {
		t.Fatal("a manager started under the brake files by the rules")
	}
	ext := &extensionRules{}
	computer := computerHooks{s, ext}
	if got := computer.HookRules(ctx, hookwire.Invocation{}); len(got) != 0 {
		t.Fatalf("the brake pushed %v", got)
	}
	rule := hookwire.HandlerConfig{ExtensionID: "demo", ContributionID: "confirm"}
	if out, err := computer.CallExtension(ctx, rule, hookwire.Invocation{}); err != nil || string(out) != "{}" || ext.calls != 0 {
		t.Fatalf("a held call ran: %s %v", out, err)
	}
	pause("all_hooks", "", false)
	if !refused() || !filed(s) {
		t.Fatal("resuming did not bring the hooks back")
	}

	// One extension rule held: the others stay. (The extensions here are stood in for, so the wiring has no row of
	// theirs to press; the pause is written as its press writes it.)
	st, ok := wiringstore.Of(s.store())
	if !ok {
		t.Fatal("no store")
	}
	if _, err := st.SetExtensionBrickPaused(ctx, managerstore.BrickHook, "demo/confirm", true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	s.hookRules.Moved()
	if got := computer.HookRules(ctx, hookwire.Invocation{}); len(got) != 1 || got[0].ID != "demo/audit" {
		t.Fatalf("one held: %v", got)
	}
	if _, err := computer.CallExtension(ctx, hookwire.HandlerConfig{ExtensionID: "demo", ContributionID: "audit"},
		hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{SessionID: "conv1"}}); err != nil || ext.calls != 1 {
		t.Fatal(err)
	}
	var trace assistantwire.WiringTrace
	wiringGet(t, s, "/api/v1/assistant/wiring/trace?domain=hook&limit=1", &trace)
	if len(trace.Items) != 1 || trace.Items[0].RuleID != "demo/audit" || trace.Items[0].Outcome != "denied" ||
		trace.Items[0].Stage != "run" || trace.Items[0].Plane != "node" {
		t.Fatalf("%+v", trace.Items)
	}
}

// A message to another Agent and an Inbox delivery each leave a row in the record: what became of it, never its words.
func TestWiringRecordsMessagesAndDeliveries(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	if res := s.mcpCall(ctx, "box", "conv1", "a2a_send", json.RawMessage(`{"machine_id":"box","session_id":"gone","text":"Secret words"}`), false); !res.IsError {
		t.Fatalf("a send to nobody: %+v", res)
	}
	if _, err := s.newInboxIngestDomain().Ingest(ctx, inboxingest.Request{Source: "ci", ExternalID: "1", Sender: inboxingest.Sender{Name: "demo"},
		Content: "Private words", DeliverToMain: true}); err != nil {
		t.Fatal(err)
	}
	var trace assistantwire.WiringTrace
	wiringGet(t, s, "/api/v1/assistant/wiring/trace?domain=a2a,inbox", &trace)
	if len(trace.Items) != 2 || trace.Items[0].Domain != "inbox" || trace.Items[0].Outcome != "delivered" ||
		trace.Items[0].RuleID != assistantwire.InboxRuleDeliverToMain || trace.Items[0].ReceiptID == "" ||
		trace.Items[1].SourceID != "a2a_send" || trace.Items[1].Outcome != "failed" || trace.Items[1].Session != "conv1" {
		t.Fatalf("%+v", trace.Items)
	}
	if raw, _ := json.Marshal(trace); strings.Contains(string(raw), "words") {
		t.Fatalf("a row carries words: %s", raw)
	}
}

// The owner's MCP sources are listed with their tools, what their calls ask is recorded, and pausing one refuses them.
func TestWiringShowsAndPausesAnMCPSource(t *testing.T) {
	s, _, settings := policyMain(t)
	var calls atomic.Int32
	upstream := demoSource(t, &calls)
	t.Cleanup(s.mcpSources.Close)
	if created := onCard(t, s, approvalops.LauncherTool, true, func() proto.ToolResult {
		return settings(fmt.Sprintf(`{"action":"add","key":"mcp_sources","value":{"id":"demo","transport":"streamable-http","url":%q,"meta":{"title":"Demo tracker"}}}`, upstream.URL))
	}); created.IsError {
		t.Fatalf("add source: %+v", created)
	}
	policyReportOf(t, onCard(t, s, "persona_settings", true, func() proto.ToolResult {
		return settings(setPolicy(`{"version":1,"roles":{"main":{"allow":["source:demo"]}}}`))
	}))

	row := func() assistantwire.WiringRow {
		t.Helper()
		_, role := wiringTools(t, s, "main")
		for _, r := range role.ServerSummaries {
			if r.ServerID == "demo" {
				return r
			}
		}
		t.Fatalf("no source row: %+v", role.ServerSummaries)
		return assistantwire.WiringRow{}
	}
	got := row()
	if got.Title != "Demo tracker" || got.Transport != "streamable-http" || got.Lazy != 1 || got.Ask != 1 || !got.Pausable {
		t.Fatalf("%+v %+v", got, got.WiringSourceFacts)
	}
	call := func() proto.ToolResult {
		done := make(chan proto.ToolResult, 1)
		go func() {
			done <- s.mcpCall(t.Context(), "server", "conv1", "demo_get_item", json.RawMessage(`{}`), true)
		}()
		allow := true
		for {
			select {
			case res := <-done:
				return res
			case <-time.After(5 * time.Millisecond):
				if ix := s.pendingInteractions(); len(ix) == 1 {
					_ = s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix[0].ID, proto.Resolution{Allow: &allow}, nil)
				}
			}
		}
	}
	if res := call(); res.IsError || calls.Load() != 1 {
		t.Fatalf("call: %+v, upstream %d", res, calls.Load())
	}
	var trace assistantwire.WiringTrace
	wiringGet(t, s, "/api/v1/assistant/wiring/trace?domain=tool", &trace)
	if len(trace.Items) == 0 || trace.Items[0].SourceID != "demo_get_item" || trace.Items[0].Outcome != "allowed" {
		t.Fatalf("%+v", trace.Items)
	}
	body, _ := json.Marshal(assistantwire.WiringPauseRequest{Target: "source", ID: got.ID, Paused: new(true)})
	if w := serveAs(s, "full", http.MethodPost, "/api/v1/assistant/wiring/pause", string(body)); w.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	if res := call(); !res.IsError || calls.Load() != 1 {
		t.Fatalf("a paused source was called: %+v, upstream %d", res, calls.Load())
	}
	if got = row(); !got.Paused {
		t.Fatalf("%+v", got)
	}
}

// A stored rule judging Persona's own calls is held by the wiring's pauses at once, by its switch or by the brake on
// every user hook; what it refused is in the record.
func TestWiringPausesAStoredHook(t *testing.T) {
	s := managerWithNodes(t)
	call := func(name, args string) proto.ToolResult {
		return s.mcpCall(t.Context(), "server", "conv1", name, json.RawMessage(args), true)
	}
	if res := call("persona_settings", `{"action":"set","key":"hooks","value":{"id":"no-list","event":"PreToolCall","match":{"tool_names":["todo_list"]},"handler":{"type":"declarative","action":"deny","reason":"not now"}}}`); res.IsError {
		t.Fatalf("%+v", res)
	}
	var out assistantwire.Wiring
	wiringGet(t, s, "/api/v1/assistant/wiring?section=hooks", &out)
	rows := out.List.Items
	i := slices.IndexFunc(rows, func(r assistantwire.WiringRow) bool { return r.RuleID == "no-list" })
	if i < 0 || !rows[i].Pausable || rows[i].Mode != "gate" {
		t.Fatalf("no stored rule row: %+v", rows)
	}
	pause := func(target, id string, paused bool) {
		t.Helper()
		body, _ := json.Marshal(assistantwire.WiringPauseRequest{Target: target, ID: id, Paused: &paused})
		if w := serveAs(s, "full", http.MethodPost, "/api/v1/assistant/wiring/pause", string(body)); w.Code != http.StatusOK {
			t.Fatalf("pause %s: %d %s", target, w.Code, w.Body)
		}
	}
	refused := func() bool { return call("todo_list", `{}`).IsError }
	if !refused() {
		t.Fatal("the rule did not hold the call")
	}
	for _, target := range []struct{ name, id string }{{"hook", rows[i].ID}, {"all_hooks", ""}} {
		pause(target.name, target.id, true)
		if refused() {
			t.Fatalf("%s paused, the rule still held", target.name)
		}
		pause(target.name, target.id, false)
		if !refused() {
			t.Fatalf("%s let go, the rule did not come back", target.name)
		}
	}
	var trace assistantwire.WiringTrace
	wiringGet(t, s, "/api/v1/assistant/wiring/trace?domain=hook", &trace)
	if len(trace.Items) != 3 || trace.Items[0].RuleID != "no-list" || trace.Items[0].Outcome != "denied" || trace.Items[0].Event != "PreToolCall" {
		t.Fatalf("%+v", trace.Items)
	}
}

// demoSource is an MCP source over HTTP with one tool, counting the calls of it.
func demoSource(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result := `{"content":[{"type":"text","text":"demo item"}]}`
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"get-item","description":"Read a demo item","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			calls.Add(1)
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// A candidate whose card is open waits for the owner, whoever raised it: a stored hook's or an MCP source's. Answered
// no, it is gone.
func TestWiringShowsAPendingDefinition(t *testing.T) {
	s, _, settings := policyMain(t)
	var calls atomic.Int32
	upstream := demoSource(t, &calls)
	t.Cleanup(s.mcpSources.Close)
	read := func(section, row string) (assistantwire.Wiring, *assistantwire.WiringRow) {
		t.Helper()
		var out assistantwire.Wiring
		wiringGet(t, s, "/api/v1/assistant/wiring?section="+section, &out)
		rows := slices.Concat(out.List.Exceptions, out.List.Items)
		if section == "tools" {
			rows = out.Tools.Roles[0].ServerSummaries
		}
		for i := range rows {
			if rows[i].RuleID == row || rows[i].WiringSourceFacts != nil && rows[i].ServerID == row {
				return out, &rows[i]
			}
		}
		return out, nil
	}
	for _, tc := range []struct{ section, row, set string }{
		{"hooks", "guard", `{"action":"set","key":"hooks","value":{"id":"guard","event":"PreToolCall","handler":{"type":"command","command":["/bin/true"]}}}`},
		{"tools", "demo", fmt.Sprintf(`{"action":"add","key":"mcp_sources","value":{"id":"demo","transport":"streamable-http","url":%q}}`, upstream.URL)},
	} {
		done := make(chan proto.ToolResult, 1)
		go func() { done <- settings(tc.set) }()
		waitFor(t, "a card", func() bool { return len(s.pendingInteractions()) == 1 })
		out, row := read(tc.section, tc.row)
		if row == nil || row.ActivationState != managerstore.BrickAwaitingApproval || *out.Alerts.AwaitingApproval != 1 || *out.Alerts.DefinitionChanged != 0 {
			t.Fatalf("%s waiting: %+v %+v", tc.row, row, out.Alerts)
		}
		allow := false
		if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), s.pendingInteractions()[0].ID, proto.Resolution{Allow: &allow}, nil); err != nil {
			t.Fatal(err)
		}
		<-done
		if out, row = read(tc.section, tc.row); row != nil || *out.Alerts.AwaitingApproval != 0 || *out.Alerts.DefinitionChanged != 0 {
			t.Fatalf("%s refused: %+v %+v", tc.row, row, out.Alerts)
		}
	}
}
