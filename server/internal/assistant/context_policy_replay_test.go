package assistant

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type contextReplayDevices struct{ *fleetDevs }

func (contextReplayDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.ContextPolicy || capability == nodeproto.LegacyLaunchContext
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
	catalog := proto.LauncherModels{Agent: "codex", CatalogFingerprint: "catalog-revision",
		Models: []proto.AgentModel{{ID: "fixture-model", Default: true, ContextCapability: capability}}}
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

func TestContextPolicySettingsToolReportsAndRefusesBeforeSaving(t *testing.T) {
	s, _, _, _ := contextReplayService(t)
	putTierProfiles(t, s, "economy", map[string]ModelTier{"standard": {Launcher: "codex"}}, nil)
	tool := func(action, value string) proto.ToolResult {
		in := map[string]any{"action": action, "key": "model_profiles.tiers"}
		if value != "" {
			in["value"] = json.RawMessage(value)
		}
		raw, _ := json.Marshal(in)
		return s.Tool(t.Context(), ToolCall{Name: "persona_settings", Arguments: raw, MachineID: "server", SessionID: "conv1"})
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
	s, _, _, _ := contextReplayService(t)
	tiers := map[string]ModelTier{"review": {Launcher: "codex", Model: "fixture-model", Speed: "standard"}}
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
	save := func(v, policy string, status int) string {
		t.Helper()
		w := request(s, http.MethodPatch, "/api/v1/model-config/tiers/review/context",
			`{"profile":"economy","version":"`+v+`","context_policy":`+policy+`}`)
		if w.Code != status {
			t.Fatalf("tier save %d %s", w.Code, w.Body)
		}
		var result struct {
			Policy json.RawMessage `json:"context_policy"`
			Code   string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return string(result.Policy) + result.Code
	}
	r := httptest.NewRequest(http.MethodPatch, "/api/v1/model-config/tiers/review/context", nil)
	r.Header.Set(assistantwire.RoleHeader, "extension")
	denied := httptest.NewRecorder()
	s.ServeHTTP(denied, r)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("extension write returned %d", denied.Code)
	}
	v := version()
	if code := save(v, `{"auto_compact_tokens":400000}`, 400); code != contextpolicy.OutOfRange {
		t.Fatalf("refusal: %s", code)
	}
	const policy = `{"auto_compact_tokens":200000}`
	if got := save(v, policy, 200); got != policy {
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
	if got := save(version(), "{}", 200); got != "{}" {
		t.Fatalf("clear receipt: %s", got)
	}
	ps, _ = storedTiers(t, s)
	if row, _ := tierOf(ps, "economy", "review"); row.ContextPolicy != nil {
		t.Fatal("clear did not restore inheritance")
	}
}
