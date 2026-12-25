package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// mainRecoveryService is an assistant whose main conversation m1 runs on the computer "server", which offers the
// launchers claude and fast, and a spare computer "spare".
func mainRecoveryService(t *testing.T) (*fakeHub, *Service, *inboxMemStore) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true
	f.settings = &Settings{Main: "m1"}
	f.sessions["spare"] = nil
	f.down = map[string]bool{}
	f.launcherList = []proto.Launcher{{Name: "claude", Source: "zshrc"}, {Name: "fast", Source: "zshrc", Model: "fast-default"}}
	f.setSessions("server", proto.Session{SessionID: "m1", Assistant: true, Status: proto.StatusIdle, State: proto.StateIdle,
		LastText: "Hello.", UpdatedAt: time.Now()})
	st := &inboxMemStore{} // it keeps the main conversation's notices
	s := newServiceOn(t, f, st)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude"})
	return f, s, st
}

// mainNotices are the notices written into the main conversation m1.
func mainNotices(t *testing.T, st *inboxMemStore) []string {
	t.Helper()
	st.imu.Lock()
	defer st.imu.Unlock()
	var out []string
	for _, r := range st.feed {
		var b noticeBody
		if r.Conversation == "m1" && r.Kind == feedNotice && json.Unmarshal(r.Body, &b) == nil {
			out = append(out, b.Text)
		}
	}
	return out
}

// mainTurn is a turn of the main conversation that began now and ended with turnError ("" an answer).
func mainTurn(t *testing.T, f *fakeHub, s *Service, turnError string) {
	t.Helper()
	ctx := context.Background()
	s.TurnStarted(ctx, SessionRef{MachineID: "server", SessionID: "m1"})
	f.setSessions("server", proto.Session{SessionID: "m1", Assistant: true, Status: proto.StatusIdle, State: proto.StateIdle,
		LastText: cmp.Or(turnError, "Done."), TurnError: turnError, UpdatedAt: time.Now()})
	s.assistantTurnSettled(ctx, "server", "m1")
}

func mainSettingsCall(t *testing.T, s *Service, args string) (string, bool) {
	t.Helper()
	r := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "m1", Arguments: json.RawMessage(args)})
	if len(r.Content) == 0 {
		t.Fatalf("%s: no answer", args)
	}
	return r.Content[0].Text, r.IsError
}

func getRecovery(t *testing.T, s *Service) (map[string]json.RawMessage, assistantwire.Recovery) {
	t.Helper()
	r := request(s, http.MethodGet, "/api/v1/assistant/recovery", "")
	if r.Code != http.StatusOK {
		t.Fatalf("GET recovery: %d %s", r.Code, r.Body.String())
	}
	var keys map[string]json.RawMessage
	var out assistantwire.Recovery
	if err := json.Unmarshal(r.Body.Bytes(), &keys); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return keys, out
}

func TestMainLauncherChangeIsCheckedLiveAndRolledBackWhenItsTurnFails(t *testing.T) {
	f, s, st := mainRecoveryService(t)
	mainTurn(t, f, s, "") // claude is known good
	before := modelRecordOf(t, s, "assistant")

	f.mu.Lock()
	f.checks = map[string]proto.LauncherCheck{"server/fast": {Error: "API Error: 401 invalid x-api-key"}}
	f.mu.Unlock()
	out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"assistant.launcher","value":"fast"}`)
	if !isErr || !strings.Contains(out, "Not saved: assistant.launcher") || !strings.Contains(out, "(401)") {
		t.Fatalf("a launcher whose check fails: %v %s", isErr, out)
	}
	if after := modelRecordOf(t, s, "assistant"); after != before {
		t.Fatalf("a refused launcher was saved: %+v → %+v", before, after)
	}

	f.mu.Lock()
	f.checks = nil
	f.mu.Unlock()
	if out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"assistant.launcher","value":"fast"}`); isErr || !strings.Contains(out, "receipt:") {
		t.Fatalf("a launcher whose check passes: %s", out)
	}
	keys, rec := getRecovery(t, s)
	if rec.Current.Launcher != "fast" || rec.Probation == nil || rec.Probation.Key != "assistant.launcher" || rec.LastKnownGood == nil ||
		rec.LastKnownGood.Launcher != "claude" || !rec.CanRevert || string(keys["probation"]) == "null" {
		t.Fatalf("after the change: %+v", rec)
	}

	mainTurn(t, f, s, "Invalid API key · Please run /login")
	_, rec = getRecovery(t, s)
	if rec.Current.Launcher != "claude" || rec.Probation != nil || rec.CanRevert || modelRecordOf(t, s, "assistant").Binding.Provider != "launcher.claude" {
		t.Fatalf("not rolled back after the failed main turn: %+v", rec)
	}
	if got := mainNotices(t, st); len(got) != 1 || !strings.Contains(got[0], "claude") {
		t.Fatalf("rollback notice: %q", got)
	}
}

func TestAssistantMachineSwitchIsCheckedOnTheTarget(t *testing.T) {
	f, s, _ := mainRecoveryService(t)
	f.mu.Lock()
	f.down["spare"] = true
	f.mu.Unlock()
	if out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"assistant.machine","value":"spare"}`); !isErr || !strings.Contains(out, "Computer spare is offline") {
		t.Fatalf("switch to an offline computer: %v %s", isErr, out)
	}
	f.mu.Lock()
	f.down["spare"] = false
	f.checks = map[string]proto.LauncherCheck{"spare/claude": {Error: "Not logged in · Please run /login"}}
	f.mu.Unlock()
	if out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"assistant.machine","value":"spare"}`); !isErr || !strings.Contains(out, "on computer spare failed") {
		t.Fatalf("switch to a computer whose check fails: %v %s", isErr, out)
	}
	if got := s.settings(context.Background()).MachineID; got != "server" {
		t.Fatalf("a refused switch moved the assistant to %q", got)
	}
	out, _ := mainSettingsCall(t, s, `{"action":"describe","key":"assistant.machine"}`)
	if !strings.Contains(out, "Risk: self") || !strings.Contains(out, "Checked first: the computer is online") {
		t.Fatalf("describe assistant.machine: %s", out)
	}
}

func TestRecoveryRoutesAndSetting(t *testing.T) {
	f, s, _ := mainRecoveryService(t)
	keys, st := getRecovery(t, s)
	for _, k := range []string{"current", "last_known_good", "probation", "can_revert"} {
		if _, ok := keys[k]; !ok {
			t.Fatalf("GET recovery lacks %s: %v", k, keys)
		}
	}
	var current map[string]string
	if err := json.Unmarshal(keys["current"], &current); err != nil || len(current) != 4 || current["launcher"] != "claude" || current["machine_id"] != "server" {
		t.Fatalf("current: %s %v", keys["current"], err)
	}
	if string(keys["last_known_good"]) != "null" || string(keys["probation"]) != "null" || st.CanRevert {
		t.Fatalf("a new assistant: %s", keys)
	}
	r := request(s, http.MethodPost, "/api/v1/assistant/recovery/revert", "{}")
	var refusal struct {
		Code string `json:"code"`
	}
	if r.Code != http.StatusConflict || json.Unmarshal(r.Body.Bytes(), &refusal) != nil || refusal.Code != "nothing_to_revert" {
		t.Fatalf("revert with nothing to revert: %d %s", r.Code, r.Body.String())
	}
	if out, isErr := mainSettingsCall(t, s, `{"action":"restore","key":"assistant.recovery"}`); !isErr || !strings.Contains(out, "Nothing to restore") {
		t.Fatalf("restore with nothing to restore: %s", out)
	}
	ext := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/recovery", nil)
	ext.Header.Set(RoleHeader, roleExtension)
	w := httptest.NewRecorder()
	if s.ServeHTTP(w, ext); w.Code != http.StatusForbidden {
		t.Fatalf("an extension read the recovery: %d", w.Code)
	}

	mainTurn(t, f, s, "")
	setModel(t, s, purposeMain, ModelBinding{Provider: "launcher.fast"}) // changed in the app, outside the check
	keys, st = getRecovery(t, s)
	if st.Current.Launcher != "fast" || st.LastKnownGood == nil || st.LastKnownGood.Launcher != "claude" || !st.CanRevert ||
		!strings.HasSuffix(strings.Trim(string(keys["last_known_good"]), "{}"), `"at":"`+st.LastKnownGood.At.Format(time.RFC3339)+`"`) {
		t.Fatalf("after a change outside the check: %s", keys)
	}
	if out, _ := mainSettingsCall(t, s, `{"action":"get","key":"assistant.recovery"}`); !strings.Contains(out, "Now: launcher fast") ||
		!strings.Contains(out, "Last known good: launcher claude") || !strings.Contains(out, "action restore goes back") {
		t.Fatalf("get assistant.recovery: %s", out)
	}
	r = request(s, http.MethodPost, "/api/v1/assistant/recovery/revert", "{}")
	var reverted struct {
		Reverted bool                   `json:"reverted"`
		Recovery assistantwire.Recovery `json:"recovery"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &reverted) != nil || !reverted.Reverted ||
		reverted.Recovery.Current.Launcher != "claude" || reverted.Recovery.CanRevert {
		t.Fatalf("revert: %d %s", r.Code, r.Body.String())
	}
	if b := modelRecordOf(t, s, purposeMain).Binding; b != (ModelBinding{}) {
		t.Fatalf("main binding after revert: %+v", b)
	}
}

func TestReadinessOffersTheLastKnownGoodSetup(t *testing.T) {
	_, s, st := readyMachine(t, proto.Session{SessionID: "m1", State: proto.StateIdle, LastText: "Invalid API key · Please run /login",
		UpdatedAt: time.Now().Add(-time.Minute)})
	good := map[string]any{"launcher": "fast", "model": "", "effort": "", "machine_id": "server", "at": time.Now().Add(-time.Hour).UTC(),
		"bindings": map[string]any{"assistant": map[string]string{"provider": "launcher.fast"}, "assistant.main": map[string]string{}}}
	if err := st.PutSetting(context.Background(), recovery.GoodKey, good); err != nil {
		t.Fatal(err)
	}
	m := readinessStep(t, getReadiness(t, s, "", "en"), StepModel)
	if m.Code != proto.TurnErrorAuthFailed || m.Action == nil || m.Action.ID != "edit_provider" || len(m.AltActions) != 2 ||
		m.AltActions[0].ID != "test_assistant" || m.AltActions[1].ID != "revert_main_model" {
		t.Fatalf("model step: %+v", m)
	}
}

// models.assistant.main is what the main conversation runs on too: its change gets the same live check, probation and
// rollback as assistant.launcher; a use Main does not run on is saved without a check.
func TestMainModelUseChangeIsCheckedLiveAndRolledBack(t *testing.T) {
	f, s, st := mainRecoveryService(t)
	mainTurn(t, f, s, "")
	f.mu.Lock()
	f.checks = map[string]proto.LauncherCheck{"server/fast": {Error: "API Error: 401 invalid x-api-key"}}
	f.mu.Unlock()
	before := modelRecordOf(t, s, "assistant.main")
	out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"models.assistant.main","value":{"provider":"launcher.fast"}}`)
	if !isErr || !strings.Contains(out, "Not saved: models.assistant.main") || modelRecordOf(t, s, "assistant.main") != before {
		t.Fatalf("a main use whose launcher check fails: %v %s", isErr, out)
	}
	if out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"models.agent.new","value":{"provider":"launcher.fast"}}`); isErr || !strings.Contains(out, "receipt:") {
		t.Fatalf("a use the main conversation does not run on was checked: %s", out)
	}
	f.mu.Lock()
	f.checks = nil
	f.mu.Unlock()
	if out, isErr := mainSettingsCall(t, s, `{"action":"set","key":"models.assistant.main","value":{"provider":"launcher.fast"}}`); isErr || !strings.Contains(out, "receipt:") {
		t.Fatalf("a main use whose check passes: %s", out)
	}
	if _, rec := getRecovery(t, s); rec.Current.Launcher != "fast" || rec.Probation == nil || rec.Probation.Key != "models.assistant.main" {
		t.Fatalf("after the change: %+v", rec)
	}
	mainTurn(t, f, s, "Invalid API key · Please run /login")
	if _, rec := getRecovery(t, s); rec.Current.Launcher != "claude" || rec.Probation != nil {
		t.Fatalf("not rolled back after the failed main turn: %+v", rec)
	}
	if got := mainNotices(t, st); len(got) != 1 {
		t.Fatalf("rollback notice: %q", got)
	}
}
