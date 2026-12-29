package assistant

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type contextReplayDevices struct{ *fleetDevs }

func (contextReplayDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.SpeedOverrides || capability == nodeproto.ContextPolicy || capability == nodeproto.LegacyLaunchContext
}

func contextReplayService(t *testing.T) (*Service, *fakeHub, *fleetDevs, *proto.ModelContextCapability) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.setSessions("box")
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	s := newTestService(t, f)
	d := newFleetDevs()
	s.devs = contextReplayDevices{d}
	capability := &proto.ModelContextCapability{
		Contract: "thread_context_v1", Version: "0.177.3", Evidence: "fixture",
		MeterBasis: "total", DefaultWindowTokens: 400000, UsablePercent: 95, AutoCompactPercent: 90,
		Window:      &proto.ContextTokenRange{Min: 100000, Max: 900000},
		AutoCompact: &proto.ContextTokenRange{Min: 10000, Max: 810000},
	}
	catalog := proto.LauncherModels{Agent: "codex", CatalogFingerprint: "catalog-revision", AllowTypedModel: new(false),
		Models: []proto.AgentModel{
			{ID: "fixture-model", Default: true, Speeds: []string{"standard", "fast"}, ContextCapability: capability},
			{ID: "other-model", ContextCapability: capability},
		}}
	answer := func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case assistantwire.DeviceLaunchersModels:
			return catalog, nil
		case DeviceLaunchersList:
			return map[string]any{"launchers": f.launcherList}, nil
		case assistantwire.DeviceSessionStart:
			var p struct {
				ID      string               `json:"resume_session_id"`
				Binding *proto.LaunchBinding `json:"context_binding"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			row := proto.Session{SessionID: p.ID, Model: "fixture-model"}
			harness.StartContextGeneration(&row, "resumed-thread", "new-generation", p.Binding)
			return map[string]any{"session": row}, nil
		}
		return map[string]any{}, nil
	}
	d.add("server", "Server").call = answer
	d.add("box", "Box").call = answer
	for _, method := range []string{assistantwire.DeviceLaunchersModels, DeviceLaunchersList, assistantwire.DeviceSessionStart} {
		f.answerNode(method, func(_ string, raw json.RawMessage) (any, error) { return answer(method, raw) })
	}
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "conv1", "server" })
	d.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle, Cwd: "/code"}})
	return s, f, d, capability
}

func TestNativeContextReplayPublishesTheWindowBeforeTheFirstReading(t *testing.T) {
	s, _, d, _ := contextReplayService(t)
	row := proto.Session{SessionID: "worker", Cwd: "/code/worker", Status: proto.StatusIdle}
	harness.StartContext(&row, "thread", nil)
	harness.DeclareContextWindow(&row, 512000)
	publish := func() *proto.ContextTelemetry {
		t.Helper()
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		var received proto.Session
		if err := json.Unmarshal(raw, &received); err != nil {
			t.Fatal(err)
		}
		d.setSessions("box", []proto.Session{received})
		got, ok := s.decoratedSession("box", row.SessionID)
		if !ok || got.Facets == nil || got.Facets.ContextTelemetry == nil {
			t.Fatal("missing context telemetry")
		}
		return got.Facets.ContextTelemetry
	}
	if got := publish(); got.State != contextpolicy.AwaitingConfirmation || got.ContextWindow != 512000 || got.LimitTokens != 0 || got.UsedTokens != nil {
		t.Fatalf("idle window = %+v", got)
	}
	harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
		Basis: contextpolicy.BasisTotal, UsableWindowTokens: 400000, AutoCompactAtTokens: 367000, UsedTokens: proto.Int64(0),
	})
	if got := publish(); got.State != contextpolicy.Effective || got.ContextWindow != 400000 || got.LimitTokens != 367000 || got.UsedTokens == nil || *got.UsedTokens != 0 {
		t.Fatalf("native summary before a reply = %+v", got)
	}
}

func TestNativeContextReplayProjectsCapacityAndMainRolloverSeparately(t *testing.T) {
	s, _, d, _ := contextReplayService(t)
	setSettings(t, s, func(v *Settings) { v.MainCompactWindow = new(400000) })
	const machine = "server"
	m, ok := s.fleetMachine(machine)
	if !ok {
		t.Fatal("fixture machine is missing")
	}
	trigger := &proto.LaunchBinding{Fingerprint: "fixture-trigger", Policy: proto.ContextPolicy{AutoCompactTokens: new(360000)}}
	window := &proto.LaunchBinding{Fingerprint: "fixture-window", Policy: proto.ContextPolicy{ContextWindowTokens: new(512000)}}
	checks := []struct {
		name, basis, state, kind string
		main                     bool
		binding                  *proto.LaunchBinding
		window, limit            int64
	}{
		{"agent capacity", contextpolicy.BasisExportedInput, contextpolicy.Effective, contextpolicy.WindowCapacity, false, nil, 512000, 512000},
		{"agent unconfirmed trigger", contextpolicy.BasisExportedInput, contextpolicy.AwaitingConfirmation, contextpolicy.WindowCapacity, false, trigger, 512000, 512000},
		{"Main with a million-token window", contextpolicy.BasisExportedInput, contextpolicy.Effective, contextpolicy.MainRollover, true, nil, 1048576, 700000},
		{"Main rollover with confirmed capacity", contextpolicy.BasisExportedInput, contextpolicy.Effective, contextpolicy.MainRollover, true, nil, 512000, 300000},
		{"Main unconfirmed trigger", contextpolicy.BasisExportedInput, contextpolicy.AwaitingConfirmation, contextpolicy.MainRollover, true, trigger, 512000, 300000},
		{"Main unconfirmed window", contextpolicy.BasisExportedInput, contextpolicy.AwaitingConfirmation, contextpolicy.MainRollover, true, window, 512000, 300000},
		{"agent confirmed trigger, window unnamed", contextpolicy.BasisTotal, contextpolicy.Effective, contextpolicy.RegularCompaction, false, window, 400000, 367000},
		{"Main confirmed trigger, window unnamed", contextpolicy.BasisTotal, contextpolicy.Effective, contextpolicy.MainRollover, true, window, 400000, 275250},
		{"Main unknown basis", "fixture_basis", contextpolicy.AwaitingConfirmation, contextpolicy.MainRollover, true, nil, 512000, 300000},
		{"Main has only a legacy window", contextpolicy.BasisExportedInput, contextpolicy.AwaitingConfirmation, "", true, nil, 0, 0},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if check.window == 1048576 {
				setSettings(t, s, func(v *Settings) { v.MainCompactWindow = nil })
				t.Cleanup(func() { setSettings(t, s, func(v *Settings) { v.MainCompactWindow = new(400000) }) })
			}
			id, cwd := "worker", "/code/worker"
			if check.main {
				id, cwd = "conv1", m.assistantCwd()
			}
			var trigger int64
			if check.basis == contextpolicy.BasisTotal {
				trigger = 367000
			}
			row := proto.Session{SessionID: id, Cwd: cwd, Status: proto.StatusIdle, ContextWindow: 200000, ContextTokens: 10000}
			harness.StartContextGeneration(&row, "native-"+id, "generation", check.binding)
			harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
				Basis: check.basis, Evidence: "agy.planner_response", UsableWindowTokens: check.window, UsedTokens: proto.Int64(128000),
				AutoCompactAtTokens: trigger,
			})
			payload, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			var received proto.Session
			if err := json.Unmarshal(payload, &received); err != nil {
				t.Fatal(err)
			}
			d.setSessions(machine, []proto.Session{received})
			published, ok := s.decoratedSession(machine, id)
			if !ok || published.Facets == nil {
				t.Fatalf("published session %q is missing", id)
			}
			reading := published.Facets.ContextTelemetry
			if reading == nil || reading.State != check.state || reading.LimitKind != check.kind || reading.LimitTokens != check.limit ||
				reading.UsedTokens == nil || *reading.UsedTokens != 128000 || reading.UsableWindowTokens != check.window || reading.AutoCompactAtTokens != trigger {
				t.Fatalf("context reading = %+v", reading)
			}
		})
	}
}

func TestContextPolicySettingsToolReportsAndRefusesBeforeSaving(t *testing.T) {
	s, f, _, capability := contextReplayService(t)
	tiers := map[string]ModelTier{"standard": {Launcher: "codex"}, "review": {Launcher: "codex", Model: "other-model"}}
	putTierProfiles(t, s, "economy", tiers, tiers)
	tool := func(action, value string) proto.ToolResult {
		in := map[string]any{"action": action, "key": "model_profiles.tiers"}
		if value != "" {
			in["value"] = json.RawMessage(value)
		}
		raw, _ := json.Marshal(in)
		return s.Tool(t.Context(), ToolCall{Name: "persona_settings", Arguments: raw, MachineID: "server", SessionID: "conv1"})
	}
	var initial struct {
		Context map[string]map[string]contextpolicy.Report
	}
	result := tool("get", "")
	if result.IsError || json.Unmarshal(result.StructuredContent, &initial) != nil {
		t.Fatalf("initial settings = %+v", result)
	}
	for _, profile := range []string{"economy", "performance"} {
		for name := range tiers {
			available := initial.Context[profile][name]
			if available.Capability == nil || available.Capability.AutoCompact == nil || available.Capability.AutoCompact.Max != 810000 ||
				!contextpolicy.Empty(&available.Requested) || available.AutoCompactSource != contextpolicy.NativeDefault {
				t.Errorf("unset %s/%s tier's available range = %+v", profile, name, available)
			}
		}
	}
	f.mu.Lock()
	reads := 0
	for _, call := range f.calls {
		if call.Method == assistantwire.DeviceLaunchersModels {
			reads++
		}
	}
	f.mu.Unlock()
	if reads != 1 {
		t.Errorf("catalog read %d times for tiers of the same launcher", reads)
	}
	const change = `{"tier":"standard","launcher":"codex","model":"fixture-model","context_policy":{"auto_compact_tokens":200000}}`
	checkReport := func(result proto.ToolResult) {
		t.Helper()
		var detail struct {
			Context map[string]map[string]contextpolicy.Report
		}
		if result.IsError || json.Unmarshal(result.StructuredContent, &detail) != nil {
			t.Fatalf("settings result = %+v", result)
		}
		report := detail.Context["economy"]["standard"]
		if report.Requested.AutoCompactTokens == nil || *report.Requested.AutoCompactTokens != 200000 ||
			report.AutoCompactSource != contextpolicy.TierDefault || report.Capability == nil || report.Capability.AutoCompact == nil ||
			report.State != contextpolicy.AwaitingConfirmation || report.Effective != nil {
			t.Fatalf("settings report = %+v", report)
		}
	}
	checkReport(tool("set", change))
	checkReport(tool("get", ""))
	refused := tool("set", `{"tier":"standard","context_policy":{"auto_compact_tokens":400000}}`)
	var failure struct {
		Code    string
		Details struct{ Field string }
	}
	if !refused.IsError || json.Unmarshal(refused.StructuredContent, &failure) != nil ||
		failure.Code != contextpolicy.OutOfRange || failure.Details.Field != "auto_compact_tokens" {
		t.Fatalf("settings refusal = %+v", refused)
	}
	checkReport(tool("get", ""))

	// This model appears only on the picker's explicit recheck of a missing ID.
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var req struct{ Refresh bool }
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		rows := proto.LauncherModels{Agent: "codex", CatalogFingerprint: "new-catalog", AllowTypedModel: new(false)}
		if req.Refresh {
			rows.Models = []proto.AgentModel{{ID: "new-model", ContextCapability: capability}}
		}
		return rows, nil
	})
	bulk := tool("set", `{"tiers":["standard","review"],"profiles":["economy"],"launcher":"codex","model":"new-model","context_policy":{"auto_compact_tokens":150000}}`)
	if bulk.IsError {
		t.Fatal(bulk.Content[0].Text)
	}
	ps, _ := storedTiers(t, s)
	for _, name := range []string{"standard", "review"} {
		tier, _ := tierOf(ps, "economy", name)
		if tier.ContextPolicy == nil || tier.ContextPolicy.AutoCompactTokens == nil || *tier.ContextPolicy.AutoCompactTokens != 150000 {
			t.Errorf("%s policy: %+v", name, tier.ContextPolicy)
		}
	}
	if other, _ := tierOf(ps, "performance", "review"); other.ContextPolicy != nil {
		t.Fatalf("edited another profile: %+v", other)
	}
}

func TestContextPolicyLauncherSavesFromNodeCatalog(t *testing.T) {
	s, _, _, _ := contextReplayService(t)
	const name = "fixture-launcher"
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{
		Name: name, Agent: "codex", BaseURL: "https://gateway.example.com", Model: "fixture-model", CompactWindow: 120000, Rev: "legacy-revision",
	}})
	const fields = `"kind":"launcher","agent":"codex","api":"messages","args":[],`
	const currentURL = `"base_url":"https://gateway.example.com",`
	path := "/api/v1/launchers/" + name
	for _, tc := range []struct{ input, code string }{
		{currentURL + `"model":"fixture-model","context_policy":{"auto_compact_tokens":400000}`, contextpolicy.OutOfRange},
		{currentURL + `"model":"fixture-model","model_context_policies":{"unlisted":{"auto_compact_tokens":200000}}`, contextpolicy.Unverified},
		{`"base_url":"https://other.example.com","model":"other-model","context_policy":{"auto_compact_tokens":200000}`, contextpolicy.Unverified},
		{currentURL + `"model":"","context_policy":{"auto_compact_tokens":200000}`, "bad_request"},
	} {
		w := request(s, http.MethodPut, path, "{"+fields+tc.input+"}")
		var rejected struct{ Code string }
		if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &rejected) != nil || rejected.Code != tc.code {
			t.Errorf("save %s = %d %s, want %s", tc.input, w.Code, w.Body, tc.code)
		}
	}
	w := request(s, http.MethodPut, path, "{"+fields+currentURL+
		`"model":"other-model","effort":"high","timeout_ms":8000,"compact_window":140000,`+
		`"models":[{"id":"other-model","context_window":500000}],`+
		`"context_policy":{"auto_compact_tokens":200000},"model_context_policies":{"fixture-model":{"context_window_tokens":500000}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("catalog-backed save = %d %s", w.Code, w.Body)
	}
	saved, _ := s.managedNamed(t.Context(), name)
	byModel := saved.ModelContextPolicies["fixture-model"]
	if !saved.ContextPolicy.Equal(&proto.ContextPolicy{AutoCompactTokens: new(200000)}) ||
		!byModel.Equal(&proto.ContextPolicy{ContextWindowTokens: new(500000)}) || saved.Catalog != nil ||
		saved.Model != "other-model" || saved.Effort != "high" || saved.TimeoutMS != 8000 || saved.CompactWindow != 140000 ||
		len(saved.Models) != 1 || saved.Models[0].ID != "other-model" || saved.Models[0].ContextWindow != 500000 {
		t.Fatalf("saved launcher policy = %+v", saved.ManagedLauncher)
	}
}

func TestContextPolicySettingsOnlyFencesRunningMismatchAndStoppedRebind(t *testing.T) {
	s, f, d, cap := contextReplayService(t)
	const id = "fixture-agent"
	onBoxTask(t, s, id, "conv1", false, "reviewed")
	original := proto.ContextPolicy{AutoCompactTokens: new(200000)}
	pin, err := contextpolicy.Bind("codex", "fixture-model", "", "catalog-revision", cap, nil,
		contextpolicy.Layer{Policy: &original, Source: contextpolicy.Override})
	if err != nil {
		t.Fatal(err)
	}
	row := proto.Session{SessionID: id, Agent: "codex", Launcher: "codex", Cwd: "/code/" + id,
		Model: "fixture-model", Status: proto.StatusWorking, State: proto.StateWorking}
	harness.StartContextGeneration(&row, "thread", "generation", pin)
	d.setSessions("box", []proto.Session{row})
	change := json.RawMessage(`{"session_id":"fixture-agent","context_policy":{"auto_compact_tokens":220000}}`)
	calls := func(method string) []json.RawMessage {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []json.RawMessage
		for _, call := range f.calls {
			if call.Device == "box" && call.Method == method {
				out = append(out, call.Params)
			}
		}
		return out
	}
	checkRefusal := func(raw json.RawMessage, code string) {
		t.Helper()
		_, err := s.sendFromTool(t.Context(), "server", "conv1", raw)
		if got, _ := contextpolicy.ErrorDetails(err); got != code {
			t.Fatalf("send refusal = %v (%s), want %s", err, got, code)
		}
		if len(calls(assistantwire.DeviceSessionStart)) != 0 || len(calls(DeviceSessionSend)) != 0 {
			t.Fatal("the refused request reached the node")
		}
	}
	checkRefusal(change, contextpolicy.RequiresRebind)
	harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
		Basis: "total", UsableWindowTokens: 380000, AutoCompactAtTokens: 180000, UsedTokens: proto.Int64(50000),
	})
	d.setSessions("box", []proto.Session{row})
	checkRefusal(json.RawMessage(`{"session_id":"fixture-agent","context_policy":{"auto_compact_tokens":200000}}`), contextpolicy.StaleBinding)
	row.Status, row.State = proto.StatusOffline, proto.StateIdle
	row.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopIdle}
	d.setSessions("box", []proto.Session{row})
	result, err := s.sendFromTool(t.Context(), "server", "conv1", change)
	var receipt struct {
		Context contextpolicy.Report
	}
	if err != nil || result.IsError || json.Unmarshal(result.StructuredContent, &receipt) != nil ||
		receipt.Context.Binding == nil || *receipt.Context.Binding.Policy.AutoCompactTokens != 220000 ||
		receipt.Context.State != contextpolicy.AwaitingConfirmation {
		t.Fatalf("stopped rebind = %+v, err = %v", result, err)
	}
	starts := calls(assistantwire.DeviceSessionStart)
	var sent map[string]json.RawMessage
	if len(starts) != 1 || json.Unmarshal(starts[0], &sent) != nil ||
		len(sent["context_binding"]) == 0 || len(sent["prompt"]) != 0 && string(sent["prompt"]) != `""` ||
		len(calls(DeviceSessionSend)) != 0 {
		t.Fatalf("settings-only rebind unexpectedly delivered a message: %s", starts)
	}
}

func TestContextPolicyModelConfigHTTPPreservesValidationDetails(t *testing.T) {
	s, _, _ := modelService(t)
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		w := modelRequest(s, method, "assistant", `{"revision":0,"context_policy":{"context_window_tokens":0}}`)
		var refused struct {
			Code    string
			Details struct {
				Field     string
				Requested *int
			}
		}
		if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &refused) != nil ||
			refused.Code != contextpolicy.OutOfRange || refused.Details.Field != "context_window_tokens" ||
			refused.Details.Requested == nil || *refused.Details.Requested != 0 {
			t.Fatalf("%s refusal: %d %s", method, w.Code, w.Body)
		}
	}
}

func TestContextPolicyTierHTTP(t *testing.T) {
	s, f, _, cap := contextReplayService(t)
	const name = "fixture-launcher"
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: name, Agent: "codex", Model: "fixture-model"},
		Share: shareSelected, ScopeMachines: []string{"box", "server"}})
	failedReads := 0
	f.answerNode(assistantwire.DeviceLaunchersModels, func(machine string, _ json.RawMessage) (any, error) {
		if machine == "server" {
			failedReads++
			return nil, errors.New("fixture node unreachable")
		}
		return proto.LauncherModels{Agent: "codex", CatalogFingerprint: "catalog-revision", Models: []proto.AgentModel{
			{ID: "default", Resolved: "fixture-model", Default: true, ContextCapability: cap},
		}}, nil
	})
	tiers := map[string]ModelTier{"review": {Launcher: name, Speed: "standard"}}
	putTierProfiles(t, s, "economy", tiers, tiers)
	version := func() string {
		t.Helper()
		w := request(s, http.MethodGet, "/api/v1/model-config", "")
		var out struct {
			Version string `json:"tier_context_version"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Version == "" {
			t.Fatalf("config %d %s", w.Code, w.Body)
		}
		return out.Version
	}
	type receipt struct {
		Policy  json.RawMessage `json:"context_policy"`
		Code    string
		Details struct {
			Field     string
			Requested int
			Range     *proto.ContextTokenRange
		}
	}
	save := func(v, policy string, status int) receipt {
		t.Helper()
		w := request(s, http.MethodPatch, "/api/v1/model-config/tiers/review/context",
			`{"profile":"economy","version":"`+v+`","context_policy":`+policy+`}`)
		if w.Code != status {
			t.Fatalf("tier save %d %s", w.Code, w.Body)
		}
		var result receipt
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	r := httptest.NewRequest(http.MethodPatch, "/api/v1/model-config/tiers/review/context", nil)
	r.Header.Set(assistantwire.RoleHeader, "extension")
	denied := httptest.NewRecorder()
	s.ServeHTTP(denied, r)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("extension write returned %d", denied.Code)
	}
	v := version()
	failed := save(v, `{"auto_compact_tokens":400000}`, 400)
	f.mu.Lock()
	unreachable := failedReads
	f.mu.Unlock()
	if unreachable != 1 || failed.Code != contextpolicy.OutOfRange || failed.Details.Field != "auto_compact_tokens" ||
		failed.Details.Requested != 400000 || failed.Details.Range == nil || failed.Details.Range.Max != 360000 {
		t.Fatalf("refusal after %d unreachable reads: %+v", unreachable, failed)
	}
	const policy = `{"auto_compact_tokens":200000}`
	if got := string(save(v, policy, 200).Policy); got != policy {
		t.Fatalf("receipt: %s", got)
	}
	save(v, "{}", 409)
	ps, state := storedTiers(t, s)
	saved, _ := tierOf(ps, "economy", "review")
	other, _ := tierOf(ps, "performance", "review")
	if !saved.ContextPolicy.Equal(&proto.ContextPolicy{AutoCompactTokens: new(200000)}) || saved.Speed != "standard" ||
		other.ContextPolicy != nil || state.Events[0].By.Kind != "device" {
		t.Fatalf("tiers %+v, history %+v", ps, state)
	}
	selected, err := s.tierContext(t.Context(), saved)
	if err != nil || selected.ContextBinding == nil || selected.ContextBinding.Model != "fixture-model" {
		t.Fatalf("tier default binding = %+v, err = %v", selected.ContextBinding, err)
	}
	if got := string(save(version(), "{}", 200).Policy); got != "{}" {
		t.Fatalf("clear receipt: %s", got)
	}
	ps, _ = storedTiers(t, s)
	if row, _ := tierOf(ps, "economy", "review"); row.ContextPolicy != nil {
		t.Fatal("clear did not restore inheritance")
	}
}

func TestContextPolicyTierHTTPDistinguishesInvalidSelectionAndStoreFailure(t *testing.T) {
	s, _, _, _ := contextReplayService(t)
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"unlisted": {Launcher: "codex", Model: "unlisted"},
		"review":   {Launcher: "codex", Model: "fixture-model"},
	}, nil)
	save := func(tier string) *httptest.ResponseRecorder {
		return request(s, http.MethodPatch, "/api/v1/model-config/tiers/"+tier+"/context",
			`{"profile":"economy","version":"0001-01-01T00:00:00Z","context_policy":{"auto_compact_tokens":200000}}`)
	}
	if w := save("unlisted"); w.Code != http.StatusBadRequest {
		t.Errorf("invalid selection = %d %s", w.Code, w.Body)
	}
	s.store().(*memStore).setFailPut(errors.New("fixture store write failed"))
	if w := save("review"); w.Code != http.StatusInternalServerError {
		t.Errorf("failed write = %d %s", w.Code, w.Body)
	}
	ps, _ := storedTiers(t, s)
	for _, tier := range []string{"unlisted", "review"} {
		if row, _ := tierOf(ps, "economy", tier); row.ContextPolicy != nil {
			t.Errorf("failed save changed %s: %+v", tier, row.ContextPolicy)
		}
	}
}

func TestSpeedSettingsReplay(t *testing.T) {
	s, f, _, _ := contextReplayService(t)
	f.launcherList[0].Source = "codex"
	ctx := t.Context()
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex", Model: "fixture-model"})
	check := func(tier, speed, want string) {
		t.Helper()
		params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "server", Params: map[string]any{"tier": tier, "speed": speed}})
		got, _ := params["speed"].(string)
		if err != nil || got != want {
			t.Fatalf("start %q/%q: %v %v, want %q", tier, speed, params, err, want)
		}
	}
	check("", "", "")
	call := func(raw string) string {
		t.Helper()
		result := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(raw), MachineID: "server", SessionID: "conv1"})
		if result.IsError {
			t.Fatal(modelGroupResultText(result))
		}
		return modelGroupResultText(result)
	}
	call(`{"action":"set","key":"launchers","value":{"name":"codex","speed":"fast"}}`)
	check("", "", "fast")
	peer := func(want string) {
		t.Helper()
		machine, _ := s.device(ctx, "server")
		params := map[string]any{}
		if err := s.preparePeerLaunch(ctx, machine, agents.Run{Launcher: "codex", Model: "fixture-model"}, agents.Named{Model: true}, params); err != nil || params["speed"] != want {
			t.Fatalf("peer speed %v want %s, %v", params, want, err)
		}
	}
	peer("fast")
	other, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "server", Params: map[string]any{"launcher": "codex", "model": "other-model"}})
	if err != nil || other["speed"] != nil {
		t.Fatalf("unsupported model inherited speed: %v %v", other, err)
	}
	check("", "standard", "standard")
	call(`{"action":"set","key":"models.agent.new","value":{"speed":"standard"}}`)
	check("", "", "standard")
	peer("standard")
	tiers := map[string]ModelTier{"review": {Launcher: "codex", Model: "fixture-model"}}
	putTierProfiles(t, s, "economy", tiers, tiers)
	w := request(s, "GET", "/api/v1/model-config", "")
	var config struct {
		Version string `json:"tier_context_version"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	body := `{"profile":"economy","version":"` + config.Version + `","speed":"fast"}`
	for _, status := range []int{200, 409} {
		w = request(s, "PATCH", "/api/v1/model-config/tiers/review/speed", body)
		if w.Code != status {
			t.Fatalf("speed edit: %d %s", w.Code, w.Body)
		}
	}
	check("review", "", "fast")
	check("review", "standard", "standard")
	call(`{"action":"set","key":"models.agent.new","value":{"speed":null}}`)
	check("", "", "fast")
	w = request(s, "PATCH", "/api/v1/launchers/codex/speed", `{"speed":""}`)
	if w.Code != 200 {
		t.Fatalf("reset %d %s", w.Code, w.Body)
	}
	check("", "", "")
}

func TestCodexCompanionStartSpeedReplay(t *testing.T) {
	s, f, _, _ := contextReplayService(t)
	f.launcherList = []proto.Launcher{
		{Name: "codex", Source: "codex", Agent: "codex"},
		{Name: "codex-ferry", Source: "ferry", Agent: "codex"},
	}
	if err := s.store().PutSetting(t.Context(), launchersZshrcKey, map[string][]proto.Launcher{
		"server": {{Name: "codex-ferry", Source: "path", Agent: "codex"}},
	}); err != nil {
		t.Fatal(err)
	}
	catalog, err := s.askLauncherModels(t.Context(), "server", "codex-ferry", false)
	if err != nil || len(catalog.Models) == 0 || len(catalog.Models[0].Speeds) != 0 {
		t.Fatalf("hosted Codex must not advertise faster starts through an older node: %+v, %v", catalog, err)
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "codex", Model: "fixture-model", Speed: "fast"},
		"deep":   {Launcher: "codex", Model: "fixture-model", Speed: "ultrafast"},
		"ferry":  {Launcher: "codex-ferry", Model: "fixture-model", Speed: "fast"},
	}, nil)
	for _, tc := range []struct{ tier, speed string }{{"review", "fast"}, {"deep", "ultrafast"}, {"ferry", ""}} {
		t.Run(tc.tier, func(t *testing.T) {
			params, err := s.AgentStartParams(t.Context(), AgentStartParams{
				MachineID: "server", Lang: "en", Params: map[string]any{"tier": tc.tier},
			})
			if tc.speed == "" {
				if err == nil || !strings.Contains(err.Error(), "cannot apply speed") {
					t.Fatalf("unsupported runtime: %v, %v", params, err)
				}
			} else if err != nil || params["speed"] != tc.speed {
				t.Fatalf("expected speed %q on the Node request, got %v, %v", tc.speed, params, err)
			}
		})
	}
}
