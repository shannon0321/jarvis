package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var modelGroupSettingKeys = []string{
	"model_config.kb",
}

func modelGroupArgs(t *testing.T, action, key string, value any) json.RawMessage {
	t.Helper()
	args := map[string]any{"action": action, "key": key}
	if value != nil {
		args["value"] = value
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func modelGroupResultText(r proto.ToolResult) string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

func putModelGroupProviders(t *testing.T, s *Service, baseURL string) string {
	t.Helper()
	key := sealedKey(t, s, "fake-model-group-credential")
	putLaunchers(t, s,
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "old-provider", Kind: "api", API: "messages", BaseURL: baseURL, Model: "old-default"}, KeySealed: key},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "new-provider", Kind: "api", API: "messages", BaseURL: baseURL, Model: "new-default"}, KeySealed: key},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "incompatible", Kind: "launcher", Agent: "unsupported", API: "responses"}, KeySealed: key},
	)
	return key
}

func TestModelGroupSettingsListAndGet(t *testing.T) {
	s, _, _ := modelService(t)
	key := putModelGroupProviders(t, s, "https://provider.invalid")
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "old-model", Effort: "low"})

	listed := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "list", "", nil)})
	if listed.IsError {
		t.Fatal(modelGroupResultText(listed))
	}
	listText := modelGroupResultText(listed)
	for _, settingKey := range modelGroupSettingKeys {
		if !strings.Contains(listText, settingKey) {
			t.Errorf("list does not expose %s", settingKey)
		}
	}

	got := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "get", "model_config.kb", nil)})
	if got.IsError {
		t.Fatal(modelGroupResultText(got))
	}
	text := modelGroupResultText(got)
	var out struct {
		Key       string          `json:"key"`
		Purpose   ModelPurpose    `json:"purpose"`
		Providers []ModelProvider `json:"providers"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("get is not a model-group view: %v; %s", err, text)
	}
	if out.Key != "model_config.kb" || out.Purpose.Effective.Provider != "launcher.old-provider" || out.Purpose.Effective.Model != "old-model" || out.Purpose.Effective.Effort != "low" || out.Purpose.Revision != 1 {
		t.Fatalf("effective binding was not read back: %+v", out)
	}
	for _, provider := range []string{"launcher.old-provider", "launcher.new-provider"} {
		if !slices.Contains(out.Purpose.ProviderIDs, provider) {
			t.Errorf("valid configured provider %s missing from %+v", provider, out.Purpose.ProviderIDs)
		}
	}
	if slices.Contains(out.Purpose.ProviderIDs, "launcher.incompatible") {
		t.Fatalf("incompatible provider offered for a background API purpose: %+v", out.Purpose.ProviderIDs)
	}
	if strings.Contains(text, "fake-model-group-credential") || strings.Contains(text, key) {
		t.Fatal("get returned a credential or its sealed representation")
	}
}

func TestModelGroupProviderSetDirectApply(t *testing.T) {
	s, _, _ := modelService(t)
	putModelGroupProviders(t, s, "https://provider.invalid")
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "old-model", Effort: "low"})
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude", Model: "keep-model"})
	before := modelRecordOf(t, s, "kb")
	unrelated := modelRecordOf(t, s, "assistant")
	args := modelGroupArgs(t, "set", "model_config.kb", "launcher.new-provider")

	result := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "main-1", Arguments: args})
	if result.IsError || len(s.pendingQuestions()) != 0 {
		t.Fatalf("direct provider change failed: %s (pending=%d)", modelGroupResultText(result), len(s.pendingQuestions()))
	}
	text := modelGroupResultText(result)
	for _, want := range []string{"launcher.old-provider", "launcher.new-provider", "old-model", "new-default", "→"} {
		if !strings.Contains(text, want) {
			t.Errorf("direct change result does not show %q: %s", want, text)
		}
	}
	after := modelRecordOf(t, s, "kb")
	if after.Revision != before.Revision+1 || after.Binding.Provider != "launcher.new-provider" || after.Binding.Model != "" || after.Binding.Effort != "" {
		t.Fatalf("direct binding did not replace the provider and clear its old fields: %+v", after)
	}
	if got := modelRecordOf(t, s, "assistant"); got.Revision != unrelated.Revision || got.Binding != unrelated.Binding {
		t.Fatalf("an unrelated model group changed: before=%+v after=%+v", unrelated, got)
	}
	readback := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "get", "model_config.kb", nil)})
	if readback.IsError || !strings.Contains(modelGroupResultText(readback), `"provider":"launcher.new-provider"`) || !strings.Contains(modelGroupResultText(readback), `"model":"new-default"`) {
		t.Fatalf("get did not read back the effective provider default: %s", modelGroupResultText(readback))
	}
}

func TestModelGroupProviderRejectsUnknownAndIncompatible(t *testing.T) {
	for _, provider := range []string{"launcher.missing", "launcher.incompatible"} {
		t.Run(provider, func(t *testing.T) {
			s, _, _ := modelService(t)
			putModelGroupProviders(t, s, "https://provider.invalid")
			setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "old-model"})
			before := modelRecordOf(t, s, "kb")
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			result := s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "set", "model_config.kb", provider)})
			text := modelGroupResultText(result)
			if !result.IsError {
				t.Fatalf("invalid provider was accepted: %s", text)
			}
			for _, valid := range []string{"launcher.old-provider", "launcher.new-provider"} {
				if !strings.Contains(text, valid) {
					t.Errorf("rejection does not list valid provider %s: %s", valid, text)
				}
			}
			if pending := s.pendingQuestions(); len(pending) != 0 {
				t.Fatalf("invalid provider created an approval card: %+v", pending)
			}
			if after := modelRecordOf(t, s, "kb"); after.Revision != before.Revision || after.Binding != before.Binding {
				t.Fatalf("invalid provider changed the model group: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestModelGroupConnectionTestDoesNotSave(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		ok     bool
	}{{"success", http.StatusOK, true}, {"failure", http.StatusUnauthorized, false}} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("x-api-key") != "fake-model-group-credential" {
					t.Error("provider check did not use its configured test credential")
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": "connection ok"}}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "synthetic connection failure"}})
			}))
			defer srv.Close()
			s, _, _ := modelService(t)
			key := putModelGroupProviders(t, s, srv.URL)
			setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "saved-model", Effort: "low"})
			before := modelRecordOf(t, s, "kb")
			result := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "test", "model_config.kb", "launcher.new-provider")})
			text := modelGroupResultText(result)
			if result.IsError {
				t.Fatalf("connection test could not return its result: %s", text)
			}
			var out struct {
				Key      string              `json:"key"`
				Provider string              `json:"provider"`
				Check    proto.LauncherCheck `json:"check"`
			}
			if err := json.Unmarshal([]byte(text), &out); err != nil {
				t.Fatalf("connection test is not structured: %v; %s", err, text)
			}
			if out.Key != "model_config.kb" || out.Provider != "launcher.new-provider" || out.Check.OK != tc.ok || out.Check.Model != "new-default" {
				t.Fatalf("unexpected connection result: %+v", out)
			}
			if tc.ok && !strings.Contains(out.Check.Answer, "connection ok") {
				t.Fatalf("successful answer missing: %+v", out.Check)
			}
			if !tc.ok && !strings.Contains(out.Check.Error, "synthetic connection failure") {
				t.Fatalf("failure detail missing: %+v", out.Check)
			}
			if calls.Load() != 1 {
				t.Fatalf("connection test made %d requests, want 1", calls.Load())
			}
			if pending := s.pendingQuestions(); len(pending) != 0 {
				t.Fatalf("read-only connection test created an approval card: %+v", pending)
			}
			if after := modelRecordOf(t, s, "kb"); after.Revision != before.Revision || after.Binding != before.Binding {
				t.Fatalf("connection test saved a model group: before=%+v after=%+v", before, after)
			}
			if strings.Contains(text, "fake-model-group-credential") || strings.Contains(text, key) {
				t.Fatal("connection test returned a credential or its sealed representation")
			}
		})
	}
}

func TestModelGroupLauncherConnectionTest(t *testing.T) {
	s, f, _ := modelService(t)
	putModelGroupProviders(t, s, "https://provider.invalid")
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "saved-model"})
	before := modelRecordOf(t, s, "kb")
	result := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", Arguments: modelGroupArgs(t, "test", "model_config.kb", "launcher.claude")})
	text := modelGroupResultText(result)
	if result.IsError {
		t.Fatalf("launcher connection test failed: %s", text)
	}
	var out struct {
		Machine string              `json:"machine"`
		Check   proto.LauncherCheck `json:"check"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.Machine != "server" || !out.Check.OK {
		t.Fatalf("unexpected launcher connection result: %+v, %v", out, err)
	}
	f.mu.Lock()
	checked := append([]string(nil), f.checked...)
	f.mu.Unlock()
	if !slices.Equal(checked, []string{"server/claude"}) {
		t.Fatalf("existing node launcher check was not reused: %v", checked)
	}
	if pending := s.pendingQuestions(); len(pending) != 0 {
		t.Fatalf("read-only launcher test created a card: %+v", pending)
	}
	if after := modelRecordOf(t, s, "kb"); after.Revision != before.Revision || after.Binding != before.Binding {
		t.Fatalf("launcher test saved a model group: before=%+v after=%+v", before, after)
	}
}

func TestModelGroupProviderApplyRechecksRevision(t *testing.T) {
	s, _, _ := modelService(t)
	putModelGroupProviders(t, s, "https://provider.invalid")
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "old-model"})
	change, err := settingEntry(t, s, "model_config.kb").Prepare(context.Background(), "set", json.RawMessage(`"launcher.new-provider"`))
	if err != nil {
		t.Fatal(err)
	}
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "concurrent-model"})
	concurrent := modelRecordOf(t, s, "kb")
	if _, err := change.Apply(context.Background()); err == nil || !strings.Contains(err.Error(), "changed after") {
		t.Fatalf("stale apply did not report refusal: %v", err)
	}
	if after := modelRecordOf(t, s, "kb"); after.Revision != concurrent.Revision || after.Binding != concurrent.Binding {
		t.Fatalf("stale apply overwrote the concurrent edit: concurrent=%+v after=%+v", concurrent, after)
	}
}

// settingEntry is one of persona_settings' assistant entries, as the tool registers it.
func settingEntry(t *testing.T, s *Service, key string) settings.Entry {
	t.Helper()
	for _, e := range (settingsRegistry{s}).Entries() {
		if e.Key == key {
			return e
		}
	}
	t.Fatalf("no setting %s", key)
	return settings.Entry{}
}

func settingsCall(t *testing.T, s *Service, args string) (string, bool) {
	t.Helper()
	r := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "c1", Arguments: json.RawMessage(args)})
	return modelGroupResultText(r), r.IsError
}

var revertTokenRe = regexp.MustCompile(`"revert_token":"([^"]+)"`)

// models.kb: an API use read, changed, reverted, reset to inherit and tested through persona_settings, on the same
// path as Settings › Model configuration's save.
func TestModelUseSettingAPIKindGetSetRevertInheritTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": "connection ok"}}})
	}))
	defer srv.Close()
	s, _, _ := modelService(t)
	key := putModelGroupProviders(t, s, srv.URL)
	setModel(t, s, "kb", ModelBinding{Provider: "launcher.old-provider", Model: "old-model", Effort: "low"})
	before := modelRecordOf(t, s, "kb")

	text, failed := settingsCall(t, s, `{"action":"get","key":"models.kb"}`)
	var got struct {
		Effective   ModelBinding `json:"effective"`
		Inherits    bool         `json:"inherits"`
		Revision    int64        `json:"revision"`
		ProviderIDs []string     `json:"provider_ids"`
	}
	if failed || json.Unmarshal([]byte(text), &got) != nil || got.Effective != before.Binding || got.Inherits || got.Revision != before.Revision ||
		!slices.Contains(got.ProviderIDs, "launcher.new-provider") || slices.Contains(got.ProviderIDs, "launcher.incompatible") {
		t.Fatalf("get: %s", text)
	}
	if strings.Contains(text, "fake-model-group-credential") || strings.Contains(text, key) {
		t.Fatal("get returned a credential or its sealed representation")
	}

	text, failed = settingsCall(t, s, `{"action":"set","key":"models.kb","value":{"provider":"launcher.new-provider"}}`)
	m := revertTokenRe.FindStringSubmatch(text)
	if failed || m == nil || !strings.Contains(text, "launcher.old-provider · old-model · effort=low") || !strings.Contains(text, "launcher.new-provider · new-default") {
		t.Fatalf("set: %s", text)
	}
	if r := modelRecordOf(t, s, "kb"); r.Revision != before.Revision+1 || r.Binding != (ModelBinding{Provider: "launcher.new-provider"}) {
		t.Fatalf("set saved %+v", r)
	}
	if text, failed = settingsCall(t, s, `{"action":"revert","value":"`+m[1]+`"}`); failed {
		t.Fatalf("revert: %s", text)
	}
	if r := modelRecordOf(t, s, "kb"); r.Binding != before.Binding {
		t.Fatalf("revert restored %+v, want %+v", r.Binding, before.Binding)
	}

	stale := modelRecordOf(t, s, "kb")
	for args, want := range map[string]string{
		`{"action":"set","key":"models.kb","value":{"revision":0,"model":"x"}}`:                      "changed after it was read",
		`{"action":"set","key":"models.kb","value":{"provider":"launcher.incompatible"}}`:            "nothing was saved",
		`{"action":"set","key":"models.kb","value":{"provider":"launcher.new-provider","temp":0.1}}`: "unknown field",
		`{"action":"set","key":"models.inbox.draft","value":{"model":"x"}}`:                          "set that key instead",
	} {
		if text, failed := settingsCall(t, s, args); !failed || !strings.Contains(text, want) {
			t.Errorf("%s: %s, want a refusal with %q", args, text, want)
		}
	}
	if r := modelRecordOf(t, s, "kb"); r != stale || len(s.pendingQuestions()) != 0 {
		t.Fatalf("a refused set changed %+v into %+v or asked a card", stale, r)
	}

	if text, failed = settingsCall(t, s, `{"action":"set","key":"models.kb","value":{"inherit":true}}`); failed {
		t.Fatalf("inherit: %s", text)
	}
	if r := modelRecordOf(t, s, "kb"); r.Binding != (ModelBinding{}) || r.Revision != stale.Revision+1 {
		t.Fatalf("inherit saved %+v", r)
	}
	if text, _ = settingsCall(t, s, `{"action":"get","key":"models.kb"}`); !strings.Contains(text, `"inherits":true`) {
		t.Fatalf("get after inherit: %s", text)
	}

	cleared := modelRecordOf(t, s, "kb")
	text, failed = settingsCall(t, s, `{"action":"test","key":"models.kb","value":"launcher.new-provider"}`)
	if failed || !strings.Contains(text, `"key":"models.kb"`) || !strings.Contains(text, `"ok":true`) || !strings.Contains(text, "connection ok") {
		t.Fatalf("test: %s", text)
	}
	if r := modelRecordOf(t, s, "kb"); r != cleared {
		t.Fatalf("test saved %+v", r)
	}
}

// models.assistant and models.agent.new: launcher uses changed, refused and tested through persona_settings, and the
// main conversation's own uses described as risk self.
func TestModelUseSettingLauncherKind(t *testing.T) {
	s := assistantLauncherFixture(t)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude", Model: "old-model", Effort: "high", ConfigDir: assistantConfigDirLegacy})
	before := modelRecordOf(t, s, "assistant")
	if text, failed := settingsCall(t, s, `{"action":"set","key":"models.assistant","value":{"model":"bad model!"}}`); !failed || !strings.Contains(text, "bad model!") {
		t.Fatalf("an invalid model id: %s", text)
	}
	if text, failed := settingsCall(t, s, `{"action":"set","key":"models.assistant","value":{"provider":"launcher.engine-codex"}}`); !failed {
		t.Fatalf("an unsupported launcher: %s", text)
	}
	if r := modelRecordOf(t, s, "assistant"); r != before {
		t.Fatalf("a refused set saved %+v", r)
	}
	text, failed := settingsCall(t, s, `{"action":"set","key":"models.assistant","value":{"provider":"launcher.fast"}}`)
	if failed || !revertTokenRe.MatchString(text) {
		t.Fatalf("set: %s", text)
	}
	if r := modelRecordOf(t, s, "assistant"); r.Binding != (ModelBinding{Provider: "launcher.fast", ConfigDir: assistantConfigDirLegacy}) {
		t.Fatalf("set saved %+v", r)
	}
	if p := purposeOf(t, s, "assistant"); p.Effective.Model != "fast-default" {
		t.Fatalf("the route reads %+v", p.Effective)
	}

	for key, risk := range map[string]string{"models.assistant": "Risk: self", "models.assistant.main": "Risk: self", "models.agent.new": "Risk: normal", "models.schedule": "Risk: normal"} {
		text, failed := settingsCall(t, s, `{"action":"describe","key":"`+key+`"}`)
		if failed || !strings.Contains(text, risk) || !strings.Contains(text, "Schema: {") {
			t.Errorf("describe %s: %s", key, text)
		}
		if self := risk == "Risk: self"; self != strings.Contains(text, "Checked first: a live probe of the launcher on the main chat's computer") {
			t.Errorf("describe %s preflight: %s", key, text)
		}
	}
	if text, _ := settingsCall(t, s, `{"action":"describe","key":"models.assistant"}`); !strings.Contains(text, `"permission_mode":{"enum":[null,"default"`) || !strings.Contains(text, "revert_token") {
		t.Errorf("describe models.assistant: %s", text)
	}

	text, failed = settingsCall(t, s, `{"action":"test","key":"models.assistant","value":"launcher.fast"}`)
	if failed || !strings.Contains(text, `"machine":"server"`) || !strings.Contains(text, `"ok":true`) {
		t.Fatalf("test: %s", text)
	}
}

// Setting bypassPermissions waits for the owner's native card; where none can be shown nothing changes.
func TestModelUseSettingBypassNeedsTheOwnersCard(t *testing.T) {
	s := assistantLauncherFixture(t)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude"})
	before := modelRecordOf(t, s, "agent.new")
	text, failed := settingsCall(t, s, `{"action":"set","key":"models.agent.new","value":{"permission_mode":"bypassPermissions"},"dry_run":true}`)
	if failed || !strings.Contains(text, "bypassPermissions") || !strings.Contains(text, "Dry run") {
		t.Fatalf("dry run: %s", text)
	}
	if text, failed = settingsCall(t, s, `{"action":"set","key":"models.agent.new","value":{"permission_mode":"bypassPermissions"}}`); !failed || !strings.Contains(text, "native card") {
		t.Fatalf("bypass without a card: %s", text)
	}
	if r := modelRecordOf(t, s, "agent.new"); r != before {
		t.Fatalf("bypass saved %+v without the owner", r)
	}
	if text, failed = settingsCall(t, s, `{"action":"set","key":"models.agent.new","value":{"permission_mode":"plan"}}`); failed {
		t.Fatalf("another permission mode: %s", text)
	}
	if r := modelRecordOf(t, s, "agent.new"); r.Binding.PermissionMode != "plan" {
		t.Fatalf("plan saved %+v", r)
	}
}
