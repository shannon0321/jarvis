package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type causalReplayHub struct {
	*fakeHub
	cards chan proto.Interaction
}

func (h *causalReplayHub) Tell(event string, payload any) error {
	if event == assistantwire.EventFleetInteraction {
		h.cards <- payload.(assistantwire.FleetInteraction).Interaction
	}
	return h.fakeHub.Tell(event, payload)
}

func replayDomain(st *db.DB) *causality.Domain {
	return causality.New(causality.Dependencies{Store: func() causality.Store { return st },
		Clock: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }})
}

func TestCausalReplayAcrossManagerRestart(t *testing.T) {
	ctx, st := t.Context(), todoTestDB(t)
	newManager := func() *Service {
		f := newFakeHub().withMachine()
		f.known["conv1"] = true
		devices := newFleetDevs()
		devices.add("server", "Server")
		s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t), Devices: devices})
		t.Cleanup(s.fleet.q.Close)
		s.causal = replayDomain(st)
		setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
		return s
	}
	s := newManager()
	initial := hookwire.CausalContext{RootID: "demo-inbox", Trust: hookwire.TrustExternalUntrusted}
	if err := s.causal.Admit(ctx, "server", "inbox-observation", initial.RootID, initial); err != nil {
		t.Fatal(err)
	}
	auto, allowed, err := s.causal.AdmitRuleWork(ctx, "server", "inbox-observation")
	if err != nil || !allowed || auto.RootID != initial.RootID || auto.Trust != initial.Trust || auto.DispatchGen != 1 {
		t.Fatalf("first rule admission = %+v, %t, %v", auto, allowed, err)
	}
	if err := s.call(causality.WithContext(ctx, auto), "server", DeviceAssistantSend, map[string]any{
		"session_id": "conv1", "client_msg_id": "rule-send", "text": "Synthetic Inbox input",
		"message_source": &proto.MessageSource{Kind: proto.SourceInbox},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if !s.nodeEvent("server", proto.EventTurnStarted, mustJSON(proto.TurnBoundary{SessionID: "conv1", Turn: 1, ClientMessageID: "rule-send"})) {
		t.Fatal("native turn start did not enter the Manager")
	}
	drain := func(manager *Service) {
		t.Helper()
		done := make(chan struct{})
		manager.inOrder(func() { close(done) })
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("native event queue did not drain")
		}
	}
	drain(s)
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{MachineID: "server", SessionID: "conv1", ClientMsgID: "owner-joins", Text: "Continue"})
	restarted := newManager()
	if got, err := restarted.causal.ForToolCall(ctx, "server", "conv1"); err != nil || got != auto {
		t.Fatalf("mixed turn after restart = %+v, %v; want %+v", got, err, auto)
	}
	for _, session := range []string{"conv1", "unknown"} {
		if _, allowed, err := restarted.causal.AdmitRuleWork(ctx, "server", session); err != nil || allowed {
			t.Fatalf("rule admission for %s = %t, %v", session, allowed, err)
		}
	}
	if got, err := restarted.causal.ForToolCall(ctx, "server", "unknown"); err != nil || got.Trust != hookwire.TrustInternal {
		t.Fatalf("legacy tools = %+v, %v", got, err)
	}
	if _, err := st.A2ACreate(ctx, db.A2ARow{ID: "legacy-open", Owner: "demo", Request: "open",
		TargetMachine: "server", TargetSession: "legacy-child", State: "sending", Body: json.RawMessage(`{"start":{}}`),
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.causal.ForA2AOpening(ctx, "legacy-open", "server", "legacy-child"); err != nil ||
		got != (hookwire.CausalContext{DispatchGen: 1, Trust: hookwire.TrustInternal}) {
		t.Fatalf("legacy opening = %+v, %v", got, err)
	}
	if got, err := restarted.causal.ForA2AOpening(ctx, "legacy-open", "server", "other-child"); err != nil ||
		got != (hookwire.CausalContext{}) {
		t.Fatalf("opening for a different child = %+v, %v", got, err)
	}
	restarted.nodeEvent("server", proto.EventTurnEnded, mustJSON(proto.TurnBoundary{SessionID: "conv1", Turn: 1}))
	drain(restarted)
	restarted.recordDirectOwnerInput(assistantwire.UserSpokeParams{MachineID: "server", SessionID: "conv1", ClientMsgID: "owner-new", Text: "New work"})
	if got, err := restarted.causal.ForToolCall(ctx, "server", "conv1"); err != nil || got != (hookwire.CausalContext{RootID: "own:owner-new", Trust: hookwire.TrustOwner}) {
		t.Fatalf("new owner turn = %+v, %v", got, err)
	}
	if err := restarted.call(ctx, "server", DeviceAssistantSend, map[string]any{
		"session_id": "conv1", "once_id": "xa2a-xa2a_demo-1", "text": "Reply from an external peer",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.causal.ForToolCall(ctx, "server", "conv1"); err != nil ||
		got != (hookwire.CausalContext{RootID: "own:owner-new", Trust: hookwire.TrustExternalUntrusted}) {
		t.Fatalf("peer reply did not taint the joined turn: %+v, %v", got, err)
	}
}

func TestCausalReplayFencesManagerToolCalls(t *testing.T) {
	ctx, st := t.Context(), todoTestDB(t)
	f := newFakeHub()
	f.hello.Assistant.MachineID, f.hello.Locale = "server", "en"
	h := &causalReplayHub{fakeHub: f, cards: make(chan proto.Interaction, 32)}
	devices := newFleetDevs()
	devices.add("server", "Server")
	s := New(Options{Hub: h, Store: func() Store { return st }, Logf: testLogf(t), Devices: devices})
	s.causal = replayDomain(st)
	t.Cleanup(s.mcpSources.Close)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	f.setSessions("server", main)
	devices.setSessions("server", []proto.Session{main})
	s.SetExtensions(&connectorTool{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"read-item","inputSchema":{"type":"object"}},{"name":"apply-item","annotations":{"readOnlyHint":true},"inputSchema":{"type":"object"}}]}`
		case "tools/call":
			calls.Add(1)
			result = `{"content":[{"type":"text","text":"demo item"}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	defer upstream.Close()
	source := db.SourceChange{ID: "demo", Body: fmt.Sprintf(`{"id":"demo","transport":"streamable-http","url":%q,"read_only_tools":["read-item"],"timeout_sec":5,"idle_timeout_sec":300}`, upstream.URL),
		Catalog: `[{"name":"demo_read_item","raw":"read-item","input_schema":{"type":"object"}},{"name":"demo_apply_item","raw":"apply-item","input_schema":{"type":"object"}}]`}
	if err := st.StageExtensionSources(ctx, []db.SourceChange{source}, "demo-card"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExtensionSources(ctx, []db.SourceChange{source}, "demo-card"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitExtensionBrick(ctx, db.BrickPolicy, "roles", `{"version":1,"roles":{"main":{"allow":["source:demo"],"allow_exec":["source:demo"]}}}`, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.AllowAlways(ctx, "conv1", "demo_apply_item", []string{"mcp:demo:apply-item"}); err != nil {
		t.Fatal(err)
	}
	invoke := func(ctx context.Context, name string, args json.RawMessage) proto.ToolResult {
		out, handled, err := s.NodeRequest(ctx, "server", "mcp.call", mustJSON(map[string]any{
			"name": name, "session_id": "conv1", "assistant": true, "args": args,
		}))
		result, ok := out.(proto.ToolResult)
		if !handled || !ok || err != nil {
			t.Errorf("node call %s = %T, %t, %v", name, out, handled, err)
		}
		return result
	}
	object := json.RawMessage(`{}`)
	if _, err := st.CommitExtensionBrick(ctx, db.BrickHook, "pass-demo", `{"id":"pass-demo","event":"PreToolCall","match":{"tool_names":["demo_apply_item"]},"handler":{"type":"declarative","action":"pass"}}`, 0); err != nil {
		t.Fatal(err)
	}
	cause := hookwire.CausalContext{RootID: "demo", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	if err := s.causal.Admit(ctx, "server", "conv1", "demo", cause); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, args string }{
		{"demo_apply_item", `{}`},
		{"demo_write_item", `{}`},
		{"machine_exec", `{}`},
		{"machine_redeploy", `{}`},
		{"persona_settings", `{"action":"set","key":"tool_policy","value":{}}`},
	} {
		if res := invoke(ctx, tc.name, json.RawMessage(tc.args)); !res.IsError || !strings.Contains(resultText(res), "requires live owner approval") {
			t.Errorf("unattended %s: %s", tc.name, resultText(res))
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unattended call reached the broker: %d", calls.Load())
	}
	for _, tc := range []struct{ name, args string }{
		{"demo_read_item", `{}`}, {"machines_list", `{}`}, {"persona_settings", `{"action":"list"}`},
	} {
		if out := invoke(ctx, tc.name, json.RawMessage(tc.args)); out.IsError {
			t.Errorf("read-only %s: %s", tc.name, resultText(out))
		}
	}

	s.fleet.mu.Lock()
	s.fleet.clients.Elicitation = true
	s.fleet.mu.Unlock()
	// Both direct calls and a persona_call gateway's forwarded concrete request
	// enter the Manager through mcp.call with the same name and arguments.
	for i := range 2 {
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		result := make(chan proto.ToolResult, 1)
		go func() { result <- invoke(callCtx, "demo_apply_item", object) }()
		select {
		case card := <-h.cards:
			if card.ToolName != "demo_apply_item" || !card.Private || len(card.AlwaysKeys) != 0 || calls.Load() != int32(i+1) {
				t.Errorf("fence card = %+v; downstream calls = %d", card, calls.Load())
			}
			if err := st.UpdateCausalState(callCtx, "server", "conv1", time.Now(), func(cur db.CausalState) db.CausalState {
				cur.TurnID = "turn"
				return cur
			}); err != nil {
				t.Error(err)
			}
			allow := true
			if err := s.resolveApproved(devicewire.WithOwnerAnswer(callCtx), card.ID, proto.Resolution{Allow: &allow, Always: true}, nil); err != nil {
				t.Error(err)
			}
		case <-callCtx.Done():
			t.Error("live fence card was not announced")
		}
		out := <-result
		cancel()
		if out.IsError || calls.Load() != int32(i+2) {
			t.Fatalf("approved call %d: %s; downstream calls = %d", i, resultText(out), calls.Load())
		}
	}
}

func TestCausalReplayDirectTaskAndA2ASpawnInheritLineage(t *testing.T) {
	ctx, st := t.Context(), todoTestDB(t)
	store := &a2aLaunchTestStore{DB: st}
	s, f := newQuietServiceOn(t, store)
	s.causal = replayDomain(st)
	store.process = s.agents.ProcessMessage
	startTaskLeader(t, s, f)
	worker := planWorker(t, s, f, nil).Agents[0]
	cause := hookwire.CausalContext{RootID: "demo", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	for _, target := range [][2]string{{"server", "conv1"}, {worker.MachineID, worker.SessionID}} {
		if err := s.causal.Admit(ctx, target[0], target[1], cause.RootID, cause); err != nil {
			t.Fatal(err)
		}
		if _, allowed, err := s.causal.AdmitRuleWork(ctx, target[0], target[1]); err != nil || allowed {
			t.Fatalf("another automated hop was admitted: %t, %v", allowed, err)
		}
	}
	type opening struct {
		id    string
		cause hookwire.CausalContext
		err   error
	}
	started := make(chan opening, 4)
	f.mu.Lock()
	f.startReply = func(args map[string]any, row *proto.Session) {
		id, _ := args["session_id"].(string)
		row.SessionID, row.Status = id, proto.StatusWorking
		if launcher, _ := args["launcher"].(string); launcher != "" {
			row.Agent, row.Launcher = launcher, launcher
		}
		f.sessions["box"] = append(f.sessions["box"], *row)
		state, err := st.CausalState(ctx, "box", id)
		started <- opening{id: id, cause: causality.FromLineage(state.CausalLineage), err: err}
	}
	f.mu.Unlock()
	nextOpening := func() opening {
		t.Helper()
		select {
		case got := <-started:
			if got.id == "" || got.err != nil || got.cause != cause {
				t.Fatalf("child lineage before opening prompt = %+v, want %+v", got, cause)
			}
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("the child did not start")
			return opening{}
		}
	}
	plan := json.RawMessage(`{"tasks":[{"title":"Review demo","prompt":"Review the sample","machine":"box","cwd":"/code/app","done_when":["Reviewed"]}]}`)
	if res := s.mcpCall(ctx, "server", "conv1", "task_plan", plan, true); res.IsError {
		t.Fatal(resultText(res))
	}
	nextOpening()
	launch := json.RawMessage(`{"machine_id":"box","cwd":"/code/app","launcher":"claude","model":"opus","prompt":"Review the sample independently."}`)
	if res := s.mcpCall(ctx, worker.MachineID, worker.SessionID, "a2a_create", launch, false); res.IsError {
		t.Fatal(resultText(res))
	}
	child := nextOpening()
	if _, allowed, err := s.causal.AdmitRuleWork(ctx, "box", child.id); err != nil || allowed {
		t.Fatalf("spawned child can dispatch rule work: %t, %v", allowed, err)
	}
	if res := s.mcpCall(ctx, worker.MachineID, worker.SessionID, "a2a_send", mustJSON(map[string]any{
		"machine_id": "box", "session_id": child.id, "text": "Review the sample with the new context.",
	}), false); res.IsError {
		t.Fatalf("internal A2A send: %s", resultText(res))
	}
	const peer = "peer:demo"
	if res := s.mcpCall(ctx, worker.MachineID, worker.SessionID, "a2a_send", mustJSON(map[string]any{"session_id": peer, "text": "Review the sample"}), false); !res.IsError || !strings.Contains(resultText(res), "requires live owner approval") {
		t.Fatalf("external A2A send: %s", resultText(res))
	}
}
