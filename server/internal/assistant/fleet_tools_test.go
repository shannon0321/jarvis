package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	store "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

func TestAndroidWiringStatusReplaysOnlyEnabledReachablePersonalComputers(t *testing.T) {
	ctx, st := t.Context(), todoTestDB(t)
	hub := newFakeHub()
	hub.hello.Locale = string(i18n.ZhHans)
	devs := &androidReplayDevices{newFleetDevs()}
	ids := []string{"phone-b", "office", "older", "away", "disabled", "phone-a"}
	for _, id := range ids {
		node := devs.add(id, id)
		node.away = id == "away"
		if id == "office" {
			node.trust = "work"
		}
		node.call = func(method string, raw json.RawMessage) (any, error) {
			var req proto.AndroidStatusRequest
			if method != nodeproto.AndroidStatus || json.Unmarshal(raw, &req) != nil || !req.Enabled || req.Language != hub.hello.Locale {
				t.Errorf("unexpected node request on %s: %s %s", id, method, raw)
			}
			return proto.AndroidStatus{Enabled: true, State: proto.AndroidLocked, Model: id, Connection: "usb", Note: "Unlock the phone."}, nil
		}
	}
	s := New(Options{Hub: hub, Store: func() Store { return st }, Devices: devs, Logf: testLogf(t)})
	t.Cleanup(s.mcpSources.Close)
	t.Cleanup(s.fleet.q.Close)
	const path = "/api/v1/assistant/wiring/android"
	const source = "android"
	const body = `{"id":"android","transport":"builtin","machines":["phone-b","older","phone-a","office","away"]}`
	wantMachines := []string{"away", "office", "older", "phone-a", "phone-b"}
	counts := map[string]int{}
	checkCalls := func(probed ...string) {
		t.Helper()
		for _, id := range probed {
			counts[id]++
		}
		for _, id := range ids {
			if got := len(devs.callsTo(id, nodeproto.AndroidStatus)); got != counts[id] {
				t.Fatalf("%s received %d Android calls, want %d", id, got, counts[id])
			}
		}
	}
	read := func(query string, machines []string, probed ...string) {
		t.Helper()
		w := serveAs(s, "full", http.MethodGet, path+query, "")
		var out assistantwire.WiringAndroidStatusResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.SourceID != "s_YW5kcm9pZA" ||
			out.Machines == nil || !slices.Equal(out.Machines, machines) || out.Statuses == nil || len(out.Statuses) != len(probed) {
			t.Fatalf("GET %s: %d %s", query, w.Code, w.Body)
		}
		for _, id := range probed {
			if status := out.Statuses[id]; !status.Enabled || status.Ready || status.State != proto.AndroidLocked ||
				status.Model != id || status.Connection != "usb" || status.Note != "Unlock the phone." {
				t.Fatalf("status on %s: %+v", id, status)
			}
		}
		checkCalls(probed...)
	}
	read("", nil)
	pending, err := st.StageExtensionBrick(ctx, db.BrickSource, source, body, "example-approval", 0)
	if err != nil {
		t.Fatal(err)
	}
	read("?machine_id=phone-a", nil)
	if _, err := st.CommitExtensionBrick(ctx, db.BrickSource, source, body, pending.Revision); err != nil {
		t.Fatal(err)
	}
	var wiring assistantwire.Wiring
	wiringGet(t, s, "/api/v1/assistant/wiring", &wiring)
	checkCalls()
	read("", wantMachines, "phone-a", "phone-b")
	read("?machine_id=phone-b", wantMachines, "phone-b")
	for _, id := range []string{"disabled", "away", "office", "older"} {
		read("?machine_id="+id, wantMachines)
	}
	if _, err := s.wiringStore().SetExtensionBrickPaused(ctx, db.BrickSource, source, true, "owner", ""); err != nil {
		t.Fatal(err)
	}
	read("", nil)
	read("?machine_id=phone-a", nil)
}

func TestAndroidMachineScopeSecurityReplay(t *testing.T) {
	ctx, st := t.Context(), todoTestDB(t)
	hub := &causalReplayHub{fakeHub: newFakeHub(), cards: make(chan proto.Interaction, 8)}
	hub.hello.Assistant.MachineID, hub.hello.Locale = "server", "en"
	devs := &androidReplayDevices{newFleetDevs()}
	const read = "android_mobile_list_apps"
	const write = "android_mobile_launch_app"
	const denied = "android_mobile_uninstall_app"
	const schema = `{"type":"object"}`
	for _, id := range []string{"server", "phone-a", "phone-b", "phone-unready", "office"} {
		node := devs.add(id, id)
		if id == "office" {
			node.trust = "work"
		}
		node.call = func(method string, raw json.RawMessage) (any, error) {
			switch method {
			case nodeproto.AndroidStatus:
				if id == "phone-unready" {
					return proto.AndroidStatus{Enabled: true, State: proto.AndroidMissingADB}, nil
				}
				return proto.AndroidStatus{Enabled: true, State: proto.AndroidReady, Ready: true}, nil
			case nodeproto.MCPSourceDiscover:
				var req proto.MCPSourceDiscoverRequest
				if err := json.Unmarshal(raw, &req); err != nil || req.Launch == nil || req.Launch.Builtin != "android" {
					return nil, fmt.Errorf("unexpected Android launch on %s: %s", id, raw)
				}
				return []mcpclient.Tool{
					{Name: "mobile_list_apps", Description: "List installed apps.", InputSchema: json.RawMessage(schema)},
					{Name: "mobile_launch_app", Description: "Launch an installed app.", InputSchema: json.RawMessage(schema)},
					{Name: "mobile_uninstall_app", Description: "Uninstall an app.", InputSchema: json.RawMessage(schema)},
				}, nil
			case nodeproto.MCPSourceCall:
				return mcpclient.ToolResult{Content: []json.RawMessage{mustJSON(map[string]string{"type": "text", "text": id})}}, nil
			}
			return nil, nil
		}
	}
	main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	hub.setSessions("server", main)
	devs.setSessions("server", []proto.Session{
		main,
		{SessionID: "limited", MachineID: "server", PaneID: "limited-pane"},
		{SessionID: "blocked", MachineID: "server", PaneID: "blocked-pane"},
	})
	s := New(Options{Hub: hub, Store: func() Store { return st }, Logf: testLogf(t), Devices: devs})
	s.SetExtensions(nil)
	s.causal = replayDomain(st)
	t.Cleanup(s.mcpSources.Close)
	t.Cleanup(s.fleet.q.Close)
	setSettings(t, s, func(v *Settings) { v.Main = main.SessionID })
	const policy = `{"version":1,"roles":{
		"phone_driver":{"extends":"worker","allow":["source:android@phone-a"],"allow_exec":["source:android"]},
		"blocked_phone":{"extends":"worker","allow":["source:android@phone-a"],"deny":["source:android"]},
		"phone_reader":{"extends":"worker","allow":["source:android@phone-unready"]},
		"phone_exec":{"extends":"worker","allow":["source:android@phone-unready"],"allow_exec":["source:android"]}
	}}`
	policyBrick, err := st.CommitExtensionBrick(ctx, db.BrickPolicy, "roles", policy, 0)
	if err != nil {
		t.Fatal(err)
	}
	hook, err := st.CommitExtensionBrick(ctx, db.BrickHook, "phone-deny", `{"id":"phone-deny","event":"PreToolCall","match":{"tool_names":["android_mobile_launch_app"]},"handler":{"type":"declarative","action":"deny","reason":"phone writes blocked"}}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.hookRules.Moved()
	var off assistantwire.Wiring
	wiringGet(t, s, "/api/v1/assistant/wiring?kind=main&status=inactive", &off)
	rows := off.Tools.Roles[0].ServerSummaries
	i := slices.IndexFunc(rows, func(r assistantwire.WiringRow) bool { return r.ServerID == "android" })
	if i < 0 || rows[i].Enabled || !rows[i].ConfigurableByMachine {
		t.Fatalf("disabled Android row = %+v", rows)
	}
	sourceRow := rows[i].ID
	toggle := func(role, machine string, enabled bool, want int) {
		t.Helper()
		body := mustJSON(assistantwire.WiringPauseRequest{Target: assistantwire.WiringMachineSource, ID: sourceRow,
			MachineID: machine, Enabled: &enabled})
		res := serveAs(s, role, http.MethodPost, "/api/v1/assistant/wiring/pause", string(body))
		if res.Code != want {
			t.Fatalf("%s %s=%t: %d %s", role, machine, enabled, res.Code, res.Body)
		}
	}
	tools := func(machine, session string, assistant bool) []byte {
		t.Helper()
		snapshot := s.sessionMCPToolsSince(ctx, machine, session, assistant, false, "")
		list, ok := snapshot["tools"].([]proto.Tool)
		if !ok || assistant && snapshot["assistant"] != true {
			t.Fatalf("%s/%s snapshot: %+v", machine, session, snapshot)
		}
		var deferred []string
		for _, tool := range list {
			if tool.DeferLoading {
				deferred = append(deferred, tool.Name)
			}
		}
		return mustJSON(map[string]any{"tools": list, "gateway": mcpserver.PersonaCallDeclaration(deferred), "disabled": snapshot["disabled"]})
	}
	workerBefore, mainBefore := tools("server", "worker", false), tools("server", main.SessionID, true)
	toggle("extension", "phone-a", true, http.StatusForbidden)
	toggle("full", "phone-unready", true, http.StatusOK)
	s.roles.Reserve("server", "limited", "phone_reader")
	if wire := tools("server", "limited", false); bytes.Contains(wire, []byte("android_")) {
		t.Fatal("the unready computer published an Android catalog")
	}
	if _, err := s.spawnRole(ctx, "server", "limited", "server", "phone_exec"); err == nil || !strings.Contains(err.Error(), "without asking the owner") {
		t.Fatalf("a grant that requires approval delegated execution without approval: %v", err)
	}
	toggle("full", "phone-unready", false, http.StatusOK)
	toggle("full", "phone-a", true, http.StatusOK)
	toggle("full", "phone-b", true, http.StatusOK)
	if wire := tools("phone-a", "worker", false); !bytes.Contains(wire, []byte(read)) ||
		!bytes.Contains(wire, []byte(write)) || bytes.Contains(wire, []byte(denied)) {
		t.Fatalf("enabled worker wire = %s", wire)
	}
	for _, tc := range []struct {
		session   string
		assistant bool
		before    []byte
	}{{"worker", false, workerBefore}, {main.SessionID, true, mainBefore}} {
		after := tools("server", tc.session, tc.assistant)
		t.Logf("%s tool wire before=%d B after=%d B delta=%d B", tc.session, len(tc.before), len(after), len(after)-len(tc.before))
		if !bytes.Equal(tc.before, after) || bytes.Contains(after, []byte("android_")) {
			t.Fatalf("%s gained Android declarations", tc.session)
		}
		res := s.mcpCallRun(ctx, "server", tc.session, read, nil, tc.assistant)
		if !res.IsError || resultText(res) != "unknown tool "+read {
			t.Fatalf("%s guessed a scoped tool: %+v", tc.session, res)
		}
	}
	call := func(machine, session, name string) proto.ToolResult {
		return s.mcpCallRun(ctx, machine, session, name, json.RawMessage(`{"machine_id":"server"}`), false)
	}
	s.roles.Reserve("server", "borrower", "phone_driver")
	s.roles.Reserve("server", "blocked", "blocked_phone")
	s.roles.Reserve("phone-b", "borrower", "phone_driver")
	s.roles.Reserve("office", "borrower", "phone_driver")
	if got := tools("server", "borrower", false); !bytes.Contains(got, []byte(read)) {
		t.Fatal("explicit borrower received no tools")
	}
	for _, tc := range []struct{ machine, session, want string }{
		{"server", "borrower", "phone-a"}, {"phone-b", "worker", "phone-b"}, {"phone-a", "worker", "phone-a"},
	} {
		if got := call(tc.machine, tc.session, read); got.IsError || resultText(got) != tc.want {
			t.Fatalf("%s/%s dialed the wrong computer: %+v", tc.machine, tc.session, got)
		}
	}
	if _, err := s.spawnRole(ctx, "phone-a", "worker", "server", "phone_driver"); err == nil || !strings.Contains(err.Error(), "role_escalation_refused") {
		t.Fatalf("local access was delegated as an explicit borrow: %v", err)
	}
	if _, err := s.spawnRole(ctx, "server", "blocked", "server", "phone_driver"); err == nil || !strings.Contains(err.Error(), "role_escalation_refused") {
		t.Fatalf("a denied pin was delegated as an explicit borrow: %v", err)
	}
	if _, err := s.spawnRole(ctx, "server", main.SessionID, "server", "phone_driver"); err != nil {
		t.Fatalf("Main could not grant the derived role: %v", err)
	}
	for _, tc := range []struct{ machine, session, name string }{
		{"server", "blocked", read}, {"office", "borrower", read}, {"server", "borrower", denied},
	} {
		if got := call(tc.machine, tc.session, tc.name); !got.IsError {
			t.Fatalf("%s/%s bypassed the ceiling or policy for %s: %+v", tc.machine, tc.session, tc.name, got)
		}
	}
	if got := call("server", "borrower", write); !got.IsError || !strings.Contains(resultText(got), "phone writes blocked") {
		t.Fatalf("Android write bypassed the owner's hook: %+v", got)
	}
	if stored, _, err := st.ExtensionBrick(ctx, db.BrickHook, hook.ID); err != nil || stored != hook {
		t.Fatalf("machine toggles changed the owner's hook: %+v %v", stored, err)
	}
	if err := st.ApplyExtensionBricks(ctx, db.BrickHook, []db.BrickChange{{ID: hook.ID, Revision: hook.Revision, Remove: true}}); err != nil {
		t.Fatal(err)
	}
	s.hookRules.Moved()
	s.fleet.mu.Lock()
	s.fleet.clients.Elicitation = true
	s.fleet.mu.Unlock()
	if err := s.causal.Admit(ctx, "server", "borrower", "external", hookwire.CausalContext{
		RootID: "external", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted,
	}); err != nil {
		t.Fatal(err)
	}
	if got := call("server", "borrower", read); got.IsError {
		t.Fatalf("read-only action in a tainted turn: %+v", got)
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result := make(chan proto.ToolResult, 1)
	go func() { result <- s.mcpCallRun(callCtx, "server", "borrower", write, nil, false) }()
	select {
	case card := <-hub.cards:
		if card.ToolName != write || card.HookRoute != "ask_owner" || len(card.AlwaysKeys) != 0 || !strings.Contains(card.Summary, "phone-a") {
			t.Fatalf("tainted write card = %+v", card)
		}
		if err := s.resolveApproved(devicewire.WithOwnerAnswer(ctx), card.ID, proto.Resolution{Allow: new(true)}, nil); err != nil {
			t.Fatal(err)
		}
	case got := <-result:
		t.Fatalf("tainted write finished before approval: %+v", got)
	case <-callCtx.Done():
		t.Fatal("tainted write did not ask the owner")
	}
	if got := <-result; got.IsError || resultText(got) != "phone-a" {
		t.Fatalf("approved write: %+v", got)
	}
	for machine, want := range map[string]int{"server": 0, "phone-a": 4, "phone-b": 1, "office": 0} {
		if got := len(devs.callsTo(machine, nodeproto.MCPSourceCall)); got != want {
			t.Fatalf("%s received %d calls, want %d", machine, got, want)
		}
	}
	_, active := wiringTools(t, s, "main")
	i = slices.IndexFunc(active.ServerSummaries, func(r assistantwire.WiringRow) bool { return r.ServerID == "android" })
	if i < 0 {
		t.Fatalf("no enabled Android row: %+v", active.ServerSummaries)
	}
	row := active.ServerSummaries[i]
	if row.RunOn != "computers" || row.MachineScope != assistantwire.MCPSourceMachine || row.Eager+row.Lazy != 2 ||
		!row.ConfigurableByMachine || !slices.Equal(row.Machines, []string{"phone-a", "phone-b"}) {
		t.Fatalf("incorrect wiring placement: %+v", row.WiringSourceFacts)
	}
	toggle("full", "phone-a", false, http.StatusOK)
	for _, machine := range []string{"server", "phone-b"} {
		if got := call(machine, "borrower", read); !got.IsError || resultText(got) != "unknown tool "+read {
			t.Fatalf("revocation on %s left the pin callable: %+v", machine, got)
		}
	}
	toggle("full", "phone-b", false, http.StatusOK)
	if got := tools("phone-b", "worker", false); bytes.Contains(got, []byte("android_")) {
		t.Fatal("turning off the last machine left tools in its catalog")
	}
	var afterOff assistantwire.Wiring
	wiringGet(t, s, "/api/v1/assistant/wiring?kind=main&status=inactive", &afterOff)
	rows = afterOff.Tools.Roles[0].ServerSummaries
	i = slices.IndexFunc(rows, func(r assistantwire.WiringRow) bool { return r.ServerID == "android" })
	if i < 0 || rows[i].Enabled || rows[i].Pausable {
		t.Fatalf("disabled Android row after the last machine was turned off = %+v", rows)
	}
	if stored, _, err := st.ExtensionBrick(ctx, db.BrickPolicy, "roles"); err != nil || stored != policyBrick {
		t.Fatalf("machine toggles changed the owner's tool policy: %+v %v", stored, err)
	}

	// Roles may reach a legacy single-node source from other computers. An explicit scope limits that same grant.
	if _, err := st.CommitExtensionBrick(ctx, db.BrickPolicy, "roles", `{"version":1,"roles":{"main":{"allow":["source:legacy","source:scoped"]},"worker":{"allow":["source:legacy","source:scoped"]}}}`, policyBrick.Revision); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"id":"legacy","transport":"stdio","command":["/demo"],"machine_id":"phone-a"}`
	const scoped = `{"id":"scoped","transport":"stdio","command":["/demo"],"machine_id":"phone-a","machine_scope":"source_machine"}`
	changes := []db.SourceChange{
		{ID: "legacy", Body: legacy, Catalog: `[{"name":"legacy_list","raw":"list","input_schema":{"type":"object"}}]`},
		{ID: "scoped", Body: scoped, Catalog: `[{"name":"scoped_list","raw":"list","input_schema":{"type":"object"}}]`},
	}
	if err := st.StageExtensionSources(ctx, changes, "custom-sources"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveExtensionSources(ctx, changes, "custom-sources"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		session   string
		assistant bool
	}{{"worker", false}, {main.SessionID, true}} {
		wire := tools("server", tc.session, tc.assistant)
		if !bytes.Contains(wire, []byte("legacy_list")) || bytes.Contains(wire, []byte("scoped_list")) {
			t.Fatalf("legacy and scoped sources were not distinguished for %s", tc.session)
		}
		res := s.mcpCallRun(ctx, "server", tc.session, "scoped_list", nil, tc.assistant)
		if !res.IsError || resultText(res) != "unknown tool scoped_list" {
			t.Fatalf("%s guessed a scoped custom tool: %+v", tc.session, res)
		}
	}
	if wire := tools("phone-a", "worker", false); !bytes.Contains(wire, []byte("scoped_list")) {
		t.Fatal("the custom source's Worker cannot discover it on its own computer")
	}
}

// A connector advertises tools available to the current conversation. Shared runner tools appear while a runner is
// registered. A2A is available to Agents, and the tool-set revision changes when advertised connector tools change.
func TestFeatureBoundToolsFollowTheirFeature(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	names := func(assistant bool) map[string]bool {
		out := map[string]bool{}
		for _, tool := range h.mcpTools(ctx, assistant) {
			out[tool.Name] = true
		}
		return out
	}
	main, agent := names(true), names(false)
	for _, name := range []string{"a2a_create", "a2a_send"} {
		if main[name] {
			t.Errorf("%s listed for the main conversation with its feature off", name)
		}
	}
	if !main["agent_read"] || !main["persona_settings"] {
		t.Errorf("the main conversation's own tools: %v", main)
	}
	for _, name := range []string{"resource_acquire"} {
		if agent[name] {
			t.Errorf("%s listed for an Agent", name)
		}
	}
	if !agent["report_to_supervisor"] {
		t.Errorf("an Agent's own tools: %v", agent)
	}
	for _, name := range []string{"todo_decisions", "todo_decision_add", "task_spawn", "dispatch_start", "dispatch_read", "a2a_report", "a2a_cancel", "persona_call"} {
		if agent[name] || main[name] {
			t.Errorf("%s is listed", name)
		}
	}
}

func TestA2ASendCannotBypassSupervisionIntoMain(t *testing.T) {
	st := todoTestDB(t)
	s, f := newQuietServiceOn(t, st)
	root := startTaskLeader(t, s, f)
	const native = "10000000-0000-0000-0000-000000000001"
	lead := root.Agents[0]
	worker := boxAgent("worker01")
	worker.StartedByPersona = true
	if err := s.linkTodoAgentWithSource(t.Context(), root.ID, "box", worker.SessionID, "Worker", worker.Cwd, worker.Agent, "", sourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(t.Context(), root.ID, func(v *Supervision) bool {
		v.Supervisor = leaderRef(lead.MachineID, lead.SessionID)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	main := proto.Session{SessionID: "conv1", Status: proto.StatusIdle}
	main.SetAliases([]string{"main-previous"})
	f.setSessions("server", main, proto.Session{SessionID: "side-chat", Status: proto.StatusIdle, Assistant: true})
	f.setSessions("box", worker, proto.Session{SessionID: lead.SessionID, SourceThreadID: native, Agent: "codex", Title: "Release supervisor", Status: proto.StatusIdle})

	res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, root.ID)))
	if res.IsError || !todoNow(s, root.ID).AwaitingMain() {
		t.Fatalf("verification failed: %+v", res)
	}
	mainAcceptsVerified(t, s, root.ID)
	for _, from := range []string{lead.SessionID, native, worker.SessionID} {
		for _, to := range []string{main.SessionID, "main-previous", "side-chat"} {
			args := mustJSON(map[string]any{"machine_id": "server", "session_id": to, "text": "Repeat the result."})
			res := s.mcpCall(t.Context(), "box", from, "a2a_send", args, false)
			want := "A2A sends to peer Agents only"
			if from == lead.SessionID {
				want = "unknown tool a2a_send"
			}
			if !res.IsError || !strings.Contains(resultText(res), want) {
				t.Errorf("%s → %s: want %q, got %+v", from, to, want, res)
			}
		}
	}
	if rows, err := st.A2AClaim(t.Context(), 1); err != nil || len(rows) != 0 {
		t.Fatalf("restricted sends queued an A2A message: %+v (%v)", rows, err)
	}
	if got := sendsTo(f, "server", "side-chat"); len(got) != 0 {
		t.Fatalf("restricted sends reached side chat: %q", got)
	}
}

// A worker's own catalog includes A2A without access to the gateway or the supervisor's tools. The Agents it starts are
// peers that may start their own; one task shares four active slots by default.
func TestWorkerCreatesA2APeersWithLegacyDispatchDisabled(t *testing.T) {
	database := todoTestDB(t)
	store := &a2aLaunchTestStore{DB: database}
	s, f := newQuietServiceOn(t, store)
	store.process = s.agents.ProcessMessage
	ctx := t.Context()
	leader := startTaskLeader(t, s, f).Agents[0].SessionID
	w := planWorker(t, s, f, nil)
	agent := w.Agents[0].SessionID
	config := filepath.Join(t.TempDir(), "manager.json")
	if err := os.WriteFile(config, []byte(`{"agents":{"dispatch":{"enabled":false,"max_active":1}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	own, err := readOwnConfig(config)
	if err != nil {
		t.Fatalf("loading legacy manager configuration: %v", err)
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "codex", Model: "preset-model", Effort: "high"},
	}, nil)
	f.mu.Lock()
	f.hello = own.over(f.hello)
	f.devices = []Device{{ID: "box", Online: true}, {ID: "server", Reachable: true}, {ID: "office", Online: true}, {ID: "offline"}}
	f.hello.Assistant.WorkMachines = []string{"office"}
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}, {Name: "claude", Agent: "claude"}}
	for i := range f.sessions["box"] {
		if row := &f.sessions["box"][i]; row.SessionID == agent {
			row.Agent, row.Launcher, row.Model, row.Effort = "codex", "codex", "preset-model", "xhigh"
		}
	}
	f.startReply = func(args map[string]any, row *proto.Session) {
		row.SessionID = args["session_id"].(string)
		row.Agent, row.Launcher = "codex", args["launcher"].(string)
		row.Model, _ = args["model"].(string)
		row.Effort, _ = args["effort"].(string)
		row.Status = proto.StatusWorking
		row.Title = w.Title
		f.sessions["box"] = append(f.sessions["box"], *row)
	}

	f.mu.Unlock()
	var names []string
	for _, tool := range s.sessionMCPTools(ctx, "box", agent, false, false) {
		names = append(names, tool.Name)
	}
	want := slices.Concat([]string{"tool_info", "report_to_supervisor"}, assistantwire.ConditionTools, assistantwire.DecisionTools,
		assistantwire.A2AToolNames)
	if !slices.Equal(names, want) {
		t.Fatalf("worker catalog = %v, want %v", names, want)
	}
	for _, tool := range s.sessionMCPTools(ctx, "box", leader, false, false) {
		if assistantwire.IsA2ATool(tool.Name) {
			t.Errorf("supervisor catalog includes %s", tool.Name)
		}
	}
	if tools := s.sessionMCPTools(ctx, "office", "work-agent", false, false); len(tools) != 2 || tools[0].Name != "tool_info" || tools[1].Name != "report_to_supervisor" {
		t.Errorf("work computer catalog = %v", tools)
	}
	if res := s.mcpCall(ctx, "box", agent, "persona_call", nil, false); !res.IsError {
		t.Errorf("a worker called the gateway: %+v", res)
	}
	if err := (agentOutbound{s}).AllowLaunch(ctx, agents.Ref{Machine: "box", Session: agent}); err != nil {
		t.Fatalf("an assigned worker was refused a launch: %v", err)
	}

	type computer struct {
		ID        string          `json:"machine_id"`
		Launchers []string        `json:"launchers"`
		Presets   []agents.Preset `json:"presets"`
	}
	discover := func() map[string]computer {
		t.Helper()
		res := s.mcpCall(ctx, "box", agent, "a2a_sessions", json.RawMessage(`{"presets":true}`), false)
		var view struct {
			Computers []computer `json:"computers"`
		}
		if res.IsError || json.Unmarshal([]byte(resultText(res)), &view) != nil {
			t.Fatalf("worker discovery: %+v", res)
		}
		out := make(map[string]computer, len(view.Computers))
		for _, computer := range view.Computers {
			out[computer.ID] = computer
		}
		return out
	}
	if got := discover(); len(got) != 2 || !slices.Contains(got["box"].Launchers, "claude") || !slices.Contains(got["server"].Launchers, "codex") ||
		!slices.ContainsFunc(got["server"].Presets, func(p agents.Preset) bool { return p.Name == "review" && p.Launcher == "codex" }) {
		t.Fatalf("online launchers and tiers with legacy dispatch disabled: %v", got)
	}
	launch := json.RawMessage(`{"machine_id":"box","cwd":"/code/app","prompt":"Review the build."}`)
	for _, caller := range []agents.Ref{{Machine: "box", Session: leader}, {Machine: "office", Session: "work-agent"}} {
		if res := s.mcpCall(ctx, caller.Machine, caller.Session, "a2a_create", launch, false); !res.IsError {
			t.Errorf("restricted caller %v launched: %+v", caller, res)
		}
	}
	for _, machine := range []string{"office", "offline", "unknown"} {
		args := json.RawMessage(strings.Replace(string(launch), `"box"`, `"`+machine+`"`, 1))
		if res := s.mcpCall(ctx, "box", agent, "a2a_create", args, false); !res.IsError {
			t.Errorf("restricted target %s accepted: %+v", machine, res)
		}
	}

	for _, name := range []string{"mcp__persona__a2a_create", "mcp_persona_abcdef01_a2a_create"} {
		res, err := s.nodeInteraction(ctx, proto.Interaction{MachineID: "box", SessionID: agent, Kind: proto.IxPermission, ToolName: name})
		if err != nil || res.Allow == nil || !*res.Allow {
			t.Fatalf("built-in A2A launch permission %s: %+v, %v", name, res, err)
		}
	}
	owner := agents.SessionCaller(agents.Ref{Machine: "box", Session: agent}).Owner
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var first string
	titles := map[string]bool{}
	for i := range agents.DefaultSpawnFanout {
		label := "Review the build"
		want := label
		if i == agents.DefaultSpawnFanout-1 {
			label = ""
			want = fmt.Sprintf("Review build %d", i)
		}
		tier := "review"
		if i == 0 {
			tier = ""
		}
		budget := ""
		if i == 0 {
			budget = `,"max_turns":2`
		}
		args := json.RawMessage(fmt.Sprintf(`{"machine_id":"box","cwd":"/code/app","prompt":"Review build %d.","title":%q,"tier":%q%s}`, i, label, tier, budget))
		res := s.mcpCall(ctx, "box", agent, "a2a_create", args, false)
		var created struct {
			Machine string `json:"machine_id"`
			Session string `json:"session_id"`
		}
		if res.IsError || json.Unmarshal([]byte(resultText(res)), &created) != nil || created.Machine != "box" || created.Session == "" {
			t.Fatalf("launch %d: %+v", i, res)
		}
		if i == 0 {
			first = created.Session
			row, ok := s.session(ctx, "box", first)
			if !ok || row.Launcher != "codex" || row.Model != "preset-model" || row.Effort != "xhigh" {
				t.Fatalf("peer did not inherit its worker's run: %+v", row)
			}
		}
		waitFor(t, "the A2A child to share its caller's task", func() bool {
			current, ok := s.todoNow(w.ID)
			return ok && slices.ContainsFunc(current.Agents, func(a TodoAgent) bool {
				return a.SessionID == created.Session && a.Source == "spawned" && a.Via == "box/"+agent
			})
		})
		row := proto.Session{SessionID: created.Session, Title: w.Title}
		s.nameAgentRow("en", "box", &row)
		if !strings.HasSuffix(row.Title, " · "+want) || titles[row.Title] {
			t.Fatalf("collaboration %d displayed %q, prior titles %v", i, row.Title, titles)
		}
		titles[row.Title] = true
		rows, err := database.A2AStarts(ctx, owner, time.Time{})
		if err != nil || len(rows) != i+1 || rows[0].TargetSession != created.Session {
			t.Fatalf("launch %d was not persisted: %+v, %v", i, rows, err)
		}
	}
	if res := s.mcpCall(ctx, "box", agent, "a2a_create", launch, false); !res.IsError || !strings.Contains(resultText(res), "the limit is 4") {
		t.Fatalf("the fifth active launch: %+v", res)
	}
	if res := s.mcpCall(ctx, "box", first, "a2a_create", json.RawMessage(`{"cwd":"/code/app","prompt":"Independently inspect the build."}`), false); !res.IsError || !strings.Contains(resultText(res), "the limit is 4") {
		t.Fatalf("nested launch bypassed the task's shared limit: %+v", res)
	}
	res := s.mcpCall(ctx, "box", first, "a2a_create", json.RawMessage(`{"cwd":"/code/app","prompt":"Independently inspect the build.","fanout_limit":5}`), false)
	if res.IsError {
		t.Fatalf("a collaborator could not launch a peer: %s", resultText(res))
	}
	waitFor(t, "the nested A2A child to keep its immediate parent", func() bool {
		current, ok := s.todoNow(w.ID)
		return ok && slices.ContainsFunc(current.Agents, func(a TodoAgent) bool {
			return a.Source == "spawned" && a.Via == "box/"+first
		})
	})
	if res := s.mcpCall(ctx, "box", first, "a2a_create", json.RawMessage(`{"cwd":"/code/app","prompt":"Check a different build."}`), false); !res.IsError || !strings.Contains(resultText(res), "the limit is 4") {
		t.Fatalf("fanout override became a permanent setting: %+v", res)
	}
	for _, id := range []string{"test-follow-up", "test-follow-up"} {
		if err := s.call(ctx, "box", DeviceSessionSendOnce, map[string]any{"session_id": first, "text": "Summarize the build.", "client_msg_id": id}, nil); err != nil {
			t.Fatalf("send-once retry used another turn: %v", err)
		}
	}
	if err := s.call(ctx, "box", DeviceSessionSendOnce, map[string]any{"session_id": first, "text": "Review more files.", "client_msg_id": "test-extra"}, nil); !errors.Is(err, agents.ErrSpawnBudgetExhausted) {
		t.Fatalf("third managed input was admitted: %v", err)
	}
	res = s.mcpCall(ctx, "box", agent, "a2a_send", json.RawMessage(fmt.Sprintf(`{"machine_id":"box","session_id":%q,"text":"Review more files."}`, first)), false)
	if !strings.Contains(resultText(res), `"delivery":"failed"`) || !strings.Contains(resultText(res), "turn budget") {
		t.Fatalf("peer send did not get a terminal budget refusal: %+v", res)
	}
}

// Drive one delivery pass on insert so the test can inspect the real persisted launch without waiting for the poller.
type a2aLaunchTestStore struct {
	*db.DB
	process  func(context.Context, string) error
	launches sync.Map // message ID to launch completion channel
}

func (s *a2aLaunchTestStore) A2ACreate(ctx context.Context, row db.A2ARow) (*db.A2ARow, error) {
	created, err := s.DB.A2ACreate(ctx, row)
	if err != nil {
		return nil, err
	}
	var body struct{ Start *agents.Start }
	if err := json.Unmarshal(created.Body, &body); err != nil {
		return nil, err
	}
	var done chan struct{}
	if body.Start != nil && body.Start.Pending {
		done = make(chan struct{})
		s.launches.Store(created.ID, done)
		defer s.launches.Delete(created.ID)
	}
	if err := s.process(ctx, created.ID); err != nil {
		return nil, err
	}
	if done != nil {
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		select {
		case <-done:
		case <-wait.Done():
			return nil, fmt.Errorf("launch did not settle: %w", wait.Err())
		}
	}
	return s.A2AGet(ctx, created.ID)
}

func (s *a2aLaunchTestStore) A2AUpdate(ctx context.Context, row db.A2ARow, next *time.Time) (bool, error) {
	updated, err := s.DB.A2AUpdate(ctx, row, next)
	if updated && err == nil && next == nil {
		if done, ok := s.launches.LoadAndDelete(row.ID); ok {
			close(done.(chan struct{}))
		}
	}
	return updated, err
}

func TestStandbyManagerDisablesA2A(t *testing.T) {
	s, f := newQuietService(t)
	ctx := t.Context()
	if (agentVisibility{s}).Config(ctx).Disabled {
		t.Fatal("the active manager turned A2A off")
	}
	f.mu.Lock()
	f.hello.Assistant.Standby = true
	f.mu.Unlock()
	if !(agentVisibility{s}).Config(ctx).Disabled {
		t.Fatal("the standby manager allowed A2A")
	}
}

func TestDeletedSessionsStayOutOfAgentToolsAndTodoMembership(t *testing.T) {
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	ctx := t.Context()
	now := time.Now().UTC()
	caller := proto.Session{SessionID: "worker-caller", Agent: "codex", Status: proto.StatusWorking, UpdatedAt: now}
	keep := proto.Session{SessionID: "kept-0001", Agent: "codex", Status: proto.StatusIdle, UpdatedAt: now, Title: "Visible Agent"}
	deleted := proto.Session{SessionID: "deleted-0001", Agent: "agy", Status: proto.StatusIdle, UpdatedAt: now.Add(time.Minute), Title: "Forgotten Agent"}
	deleted.SetAliases([]string{"legacy-0001"})
	archived := proto.Session{SessionID: "archived-0001", Agent: "codex", Archived: true, Status: proto.StatusIdle, UpdatedAt: now}
	old := proto.Session{SessionID: "stale-0001", Agent: "codex", SourceKind: "codex_history", Status: proto.StatusOffline, UpdatedAt: now.Add(-7 * 24 * time.Hour)}
	native := proto.Session{SessionID: "native-0001", Agent: "codex", Status: proto.StatusIdle, UpdatedAt: now}
	native.SetDeleted(true)
	f.setSessions("box", caller, keep, deleted, archived, old, native)
	f.mu.Lock()
	f.hello.SessionDeletions = sessionlist.ByMachine{"box": {"legacy-0001": now, "cleared-0001": now}}
	f.mu.Unlock()

	res := s.mcpCall(ctx, "box", caller.SessionID, "a2a_sessions", nil, false)
	if out := resultText(res); res.IsError || !strings.Contains(out, keep.SessionID) {
		t.Fatalf("discovery: %s", out)
	} else {
		for _, row := range []proto.Session{deleted, archived, old, native} {
			if strings.Contains(out, row.SessionID) {
				t.Fatalf("leaked %s: %s", row.SessionID, out)
			}
		}
	}
	for _, state := range []string{"all", "archived"} {
		out, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"state": state})
		if err != nil || strings.Contains(out, deleted.SessionID) || strings.Contains(out, native.SessionID) ||
			!strings.Contains(out, archived.SessionID) {
			t.Fatalf("agents_list %s: %s, %v", state, out, err)
		}
	}
	for _, tool := range []string{"agent_read", "agent_send", "agent_archive"} {
		args := map[string]any{"session_id": deleted.SessionID}
		if tool == "agent_send" {
			args["text"] = "Hello"
		}
		if _, err := runJSON(t, s, "conv1", tool, args); err == nil {
			t.Fatalf("%s reached deleted Agent", tool)
		}
	}

	for _, operation := range []struct{ name, args string }{
		{"a2a_read", `{"machine_id":"box","session_id":"deleted-0001"}`},
		{"a2a_send", `{"machine_id":"box","session_id":"deleted-0001","text":"hello"}`},
	} {
		if got := s.mcpCall(ctx, "box", caller.SessionID, operation.name, json.RawMessage(operation.args), false); !got.IsError {
			t.Fatalf("%s reached deleted Agent: %s", operation.name, resultText(got))
		}
	}

	item, err := s.createTodo(ctx, "A kept task", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, item.ID, "box", "cleared-0001", "Deleted member", "/work", "codex"); err != nil {
		t.Fatal(err)
	}
	out, err := runJSON(t, s, "conv1", "todo_get", map[string]any{"id": item.ID})
	if err != nil || strings.Contains(out, "Deleted member") || !strings.Contains(out, item.Title) {
		t.Fatalf("todo_get leaked a deleted member: %s, %v", out, err)
	}
}

func TestDeletedTodoIsAbsentFromSearchAndStaleReferences(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	deleted, err := s.createTodo(ctx, "Removed checklist", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.removeTodo(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := runJSON(t, s, "conv1", "todo_get", map[string]any{"id": deleted.ID}); err == nil {
		t.Fatal("todo_get resolved a deleted to-do")
	}
	got, err := runJSON(t, s, "conv1", "todo_list", map[string]any{"status": "all", "query": deleted.Title})
	if err != nil || strings.Contains(got, deleted.ID) || strings.Contains(got, deleted.Title) {
		t.Fatalf("todo_list leaked a deleted to-do: %s, %v", got, err)
	}
	presented := s.visibleTodoReferences(Todo{PartOf: deleted.ID, After: []string{deleted.ID}})
	if presented.PartOf != "" || len(presented.After) != 0 {
		t.Fatalf("stale relationship: %+v", presented)
	}
}

func (s *Service) sessionMCPTools(ctx context.Context, machine, session string, assistant, guestHint bool) []proto.Tool {
	tools, _, err := s.sessionMCPToolsChecked(ctx, machine, session, assistant, guestHint)
	if err != nil {
		s.logf("mcp tools: %v", err)
		return []proto.Tool{}
	}
	return tools
}

func TestManagedCodexWorkerCallsFollowTheNativeThread(t *testing.T) {
	const (
		machine = "mac"
		worker  = "codex-10000000000000000000000000000001"
		retired = "codex-10000000000000000000000000000002"
		thread  = "20000000-0000-4000-8000-000000000001"
		peer    = "peer-agent"
	)
	for _, tc := range []struct {
		name     string
		legacy   bool
		shadow   bool
		resuming bool
	}{
		{name: "runtime thread"},
		{name: "history under the raw thread ID", shadow: true},
		{name: "model resume with retired and archived rows", shadow: true, resuming: true},
		{name: "old node with the history row suppressed", legacy: true},
		{name: "old node with a history row", legacy: true, shadow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			st := todoTestDB(t)
			ft := newFleetTestOn(t, st)
			s := ft.s
			root := t.TempDir()
			t.Setenv("PERSONA_HOME", root)
			ft.d.mu.Lock()
			ft.d.machines[machine].kind, ft.d.machines[machine].dataDir = "local", root
			ft.d.mu.Unlock()
			item, err := s.createTodo(ctx, "Verify the release", "", "conv1", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.linkTodoAgent(ctx, item.ID, machine, worker, "Release worker", "/work/app", "codex"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.updateSupervision(ctx, item.ID, func(v *Supervision) bool {
				v.Supervisor = "conv1"
				return true
			}); err != nil {
				t.Fatal(err)
			}
			row := proto.Session{SessionID: worker, Agent: "codex", SourceKind: proto.SourceRuntime, SourceInstanceID: "codex",
				SourceThreadID: thread, StartedByPersona: true, Status: proto.StatusWorking, Title: thread, Cwd: "/work/app"}
			if tc.legacy {
				row.SourceThreadID = ""
				dir := filepath.Join(root, "companions")
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "codex.json"), mustJSON([]map[string]string{
					{"session_id": worker, "thread": thread},
					{"session_id": "codex-historical-unlisted", "thread": thread},
				}), 0600); err != nil {
					t.Fatal(err)
				}
			}
			rows := []proto.Session{row, {SessionID: peer, Status: proto.StatusIdle, Agent: "claude", Title: "Peer agent"}}
			if tc.shadow {
				rows = append(rows, proto.Session{SessionID: thread, Agent: "codex", SourceKind: "codex_history",
					SourceThreadID: thread, Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Read: true}})
			}
			if tc.resuming {
				rows[0].Model, rows[0].Status = "new-model", proto.StatusOffline
				old := row
				old.SessionID, old.Status = retired, proto.StatusOffline
				archived := row
				archived.SessionID, archived.Archived = "codex-archived", true
				rows = append(rows, old, archived)
			}
			ft.d.setSessions(machine, rows)
			call := func(name string, args map[string]string) proto.ToolResult {
				t.Helper()
				out, handled, err := s.NodeRequest(ctx, machine, "mcp.call", mustJSON(map[string]any{
					"name": name, "args": args, "session_id": thread, "assistant": false, "guest": false,
				}))
				res, typed := out.(proto.ToolResult)
				if err != nil || !handled || !typed || res.IsError {
					t.Fatalf("%s: handled=%v err=%v result=%+v", name, handled, err, out)
				}
				return res
			}
			got := call("report_to_supervisor", map[string]string{"kind": "progress", "text": "Release checks passed."})
			if !strings.Contains(resultText(got), "Noted for your supervisor") {
				t.Fatalf("report result: %+v", got)
			}
			if progress := todoNow(s, item.ID).Supervision.Progress; progress == nil || progress.Text != "Release checks passed." {
				t.Fatalf("report did not reach worker's to-do: %+v", progress)
			}
			got = call("a2a_send", map[string]string{"machine_id": machine, "session_id": peer, "text": "Review the result."})
			var receipt struct {
				InputID string `json:"input_id"`
			}
			if err := json.Unmarshal([]byte(resultText(got)), &receipt); err != nil || receipt.InputID == "" {
				t.Fatalf("send result: %+v", got)
			}
			sent, err := st.A2AGet(ctx, strings.TrimPrefix(receipt.InputID, proto.A2ADeliveryPrefix))
			if err != nil || sent == nil || sent.SourceSession != worker || strings.Contains(string(sent.Body), thread) {
				t.Fatalf("A2A sender did not use the public ID and title: %+v (%v)", sent, err)
			}
		})
	}
}

func TestRotatedClaudeDesktopSessionVisibleInAgentListPastDeletedAlias(t *testing.T) {
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	ctx := t.Context()
	now := time.Now().UTC()
	oldDelete := now.Add(-72 * time.Hour)

	active := proto.Session{
		SessionID:  "desktop-current-0001",
		Agent:      "claude",
		SourceKind: proto.SourceClaudeDesktop,
		Status:     proto.StatusIdle,
		UpdatedAt:  now,
		Title:      "Active Desktop Thread",
	}
	active.SetAliases([]string{"desktop-prior-0001"})
	stale := proto.Session{
		SessionID:  "desktop-stale-0001",
		Agent:      "claude",
		SourceKind: proto.SourceClaudeDesktop,
		Status:     proto.StatusOffline,
		UpdatedAt:  oldDelete.Add(-time.Hour),
		Title:      "Deleted Desktop Thread",
	}
	f.setSessions("box", active, stale)
	f.mu.Lock()
	f.hello.SessionDeletions = sessionlist.ByMachine{
		"box": {
			"desktop-prior-0001": oldDelete,
			"desktop-stale-0001": oldDelete,
		},
	}
	f.mu.Unlock()

	out, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"machine": "box", "state": "all"})
	if err != nil {
		t.Fatalf("agents_list: %v", err)
	}
	if !strings.Contains(out, active.SessionID) || strings.Contains(out, stale.SessionID) {
		t.Fatalf("agents_list mismatch: %s", out)
	}
	if s.sessionDeleted(ctx, "box", active.SessionID) {
		t.Fatal("active rotated desktop session reported as deleted")
	}
	if !s.sessionDeleted(ctx, "box", stale.SessionID) {
		t.Fatal("unchanged deleted desktop session reported as visible")
	}
	if !s.sessionDeleted(ctx, "box", "desktop-prior-0001") {
		t.Fatal("deleted un-listed prior alias reported as visible")
	}
}

func TestKnowledgeMountedSessionCatalogAndCalls(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	dir := t.TempDir()
	root := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	eng := store.New(store.Options{StateDir: dir, Git: func(_ context.Context, wd string, args ...string) (string, error) {
		if args[0] == "symbolic-ref" {
			return "knowledge", nil
		}
		if args[1] == "--absolute-git-dir" {
			return filepath.Join(wd, ".git"), nil
		}
		return wd, nil
	}})
	s.knowledge = knowledge.New(knowledge.Dependencies{Store: eng})
	before := s.toolsCursor(ctx, "box", "worker", false, "a")
	if err := eng.Configure(ctx, store.Store{Mode: "local", Path: root}); err != nil {
		t.Fatal(err)
	}
	if before == s.toolsCursor(ctx, "box", "worker", false, "a") {
		t.Fatal("mount did not invalidate tools")
	}
	lead := startTaskLeader(t, s, f).Agents[0].SessionID
	for i, tools := range [][]proto.Tool{
		s.sessionMCPTools(ctx, "server", "conv1", true, false),
		s.sessionMCPTools(ctx, "box", "worker", false, false),
		s.sessionMCPTools(ctx, "box", lead, false, false),
		s.runtimeLeaderTools(ctx, "box", lead, false),
	} {
		for _, name := range prompts.KnowledgeTools {
			// Every role declares knowledge reads and search up front. Scans and writes load on demand.
			lazy := name != "knowledge_read" && name != "knowledge_search"
			if !slices.ContainsFunc(tools, func(t proto.Tool) bool { return t.Name == name && t.DeferLoading == lazy }) {
				t.Fatalf("%d: missing or wrongly deferred %s", i, name)
			}
		}
	}
	for _, caller := range []struct {
		machine, session string
		assistant        bool
	}{{"server", "conv1", true}, {"box", "worker", false}, {"box", lead, false}} {
		res := s.mcpCall(ctx, caller.machine, caller.session, "knowledge_scan", json.RawMessage(`{"match":"*"}`), caller.assistant)
		if res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, "matches") {
			t.Fatalf("call from %s: %+v", caller.session, res)
		}
	}
}

func TestAgentsListOmitsOffLauncherForOnLauncherRuntimeClaudeAndAllowsA2AInherit(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	now := time.Now().UTC()
	onLauncher := proto.Session{
		SessionID:        "11111111-2222-3333-4444-555555555555",
		SourceKind:       proto.SourceRuntime,
		SourceInstanceID: "claude",
		Agent:            "claude",
		Launcher:         "claude-custom",
		Model:            "claude-sonnet-5-6",
		Effort:           "max",
		Cwd:              "/code/app",
		Status:           proto.StatusWorking,
		UpdatedAt:        now,
	}
	bareResume := proto.Session{
		SessionID:   "66666666-7777-8888-9999-aaaaaaaaaaaa",
		Agent:       "claude",
		Launcher:    "claude-custom",
		OffLauncher: true,
		Cwd:         "/code/app",
		Status:      proto.StatusIdle,
		UpdatedAt:   now,
	}
	f.setSessions("box", onLauncher, bareResume)

	out, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"machine": "box", "state": "all"})
	if err != nil {
		t.Fatalf("agents_list: %v", err)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, onLauncher.SessionID) && strings.Contains(line, "off_launcher") {
			t.Fatalf("runtime session falsely flagged off_launcher: %s", line)
		}
		if strings.Contains(line, bareResume.SessionID) && !strings.Contains(line, "off_launcher") {
			t.Fatalf("bare resumed session missing off_launcher warning: %s", line)
		}
	}
	got, err := agents.ResolveRun(agents.Run{}, agents.Run{}, onLauncher)
	if err != nil || got.Launcher != "claude-custom" || got.Model != "claude-sonnet-5-6" || got.Effort != "max" {
		t.Fatalf("ResolveRun on-launcher runtime Claude = %+v, %v", got, err)
	}
	if _, err := agents.ResolveRun(agents.Run{}, agents.Run{}, bareResume); err == nil {
		t.Fatal("ResolveRun inherited launcher from an off_launcher session")
	}
}
