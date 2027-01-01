package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// assistant.admission is one of persona_settings' own settings, so the assistant sees it in list (prefix assistant.) and can read
// and (after the phone approval card) change it.
func TestAdmissionSettingIsListedAndReadable(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	r := s.Tool(context.Background(), ToolCall{Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"list","prefix":"assistant."}`)})
	if !strings.Contains(r.Content[0].Text, admissionSettingsKey+" get,set") {
		t.Fatalf("the settings list does not name %s: %s", admissionSettingsKey, r.Content[0].Text)
	}
	r = s.Tool(context.Background(), ToolCall{Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"get","key":"assistant.admission"}`)})
	var got AdmissionSettings
	if err := json.Unmarshal([]byte(r.Content[0].Text), &got); err != nil {
		t.Fatalf("get must return a valid AdmissionSettings JSON object: %v (%q)", err, r.Content[0].Text)
	}
	r = s.Tool(t.Context(), ToolCall{Name: "persona_settings",
		Arguments: json.RawMessage(`{"action":"describe","key":"assistant.admission"}`)})
	if text := r.Content[0].Text; r.IsError || !strings.Contains(text, "quota_groups") || strings.Contains(text, "launcher_groups") {
		t.Fatalf("gateway settings description: %s", text)
	}
}

// The setting refuses groups that could not be applied as written.
func TestAdmissionLauncherGroupValidation(t *testing.T) {
	ok := AdmissionSettings{QuotaGroups: []LauncherGroup{testPool, {Name: "other", Launchers: []string{"free"}, QuotaPool: testPool.QuotaPool}}}
	if err := ok.validate(); err != nil {
		t.Fatalf("valid groups refused: %v", err)
	}
	for name, groups := range map[string][]LauncherGroup{
		"no name":         {{Launchers: []string{"work"}}},
		"no launcher":     {{Name: "pool"}},
		"empty launcher":  {{Name: "pool", Launchers: []string{" "}}},
		"duplicate name":  {{Name: "pool", Launchers: []string{"a"}}, {Name: "pool", Launchers: []string{"b"}}},
		"launcher in two": {{Name: "one", Launchers: []string{"work"}}, {Name: "two", Launchers: []string{"work"}}},
	} {
		for i := range groups {
			groups[i].QuotaPool = testPool.QuotaPool
		}
		if err := (AdmissionSettings{QuotaGroups: groups}).validate(); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
}

func TestLegacyAdmissionSettingsIgnoreCapsAndKeepGatewayBindings(t *testing.T) {
	raw := json.RawMessage(`{
        "enabled":true, "direction_cap":1, "direction_cap_by_project":{"example":1},
        "max_claude_procs":1, "hub_max_claude_procs":1, "min_memory_bytes":-1,
        "load_per_core":"obsolete", "machines":{"busy":{"max_claude_procs":1}},
        "unknown":{"future":true},
        "launcher_groups":[{"name":"legacy","launchers":["other"],"cap":3},{"name":"pool","launchers":["work","work-2"],"cap":1,
            "quota_pool":{"source":"fixture-pool","provider":"claude"}}]
    }`)
	var settings Settings
	if err := json.Unmarshal([]byte(`{"admission":`+string(raw)+`,"timezone":"UTC"}`), &settings); err != nil || settings.Timezone != "UTC" {
		t.Fatalf("legacy settings: timezone = %q, err = %v", settings.Timezone, err)
	}
	st := &memStore{}
	if err := st.PutSetting(t.Context(), admissionSettingsKey, raw); err != nil {
		t.Fatal(err)
	}
	s := newServiceOn(t, newFakeHub().withMachine(), st)
	pool, ok := s.gatewayPool(t.Context(), "work-2")
	if !ok || pool.Source != "fixture-pool" || pool.Provider != "claude" {
		t.Fatalf("gateway binding = %+v, found = %v", pool, ok)
	}
	got, err := s.getAdmission(t.Context())
	if err != nil || strings.Contains(got, "cap") || strings.Contains(got, "procs") || strings.Contains(got, "load_per_core") {
		t.Fatalf("retired fields in setting: %s, %v", got, err)
	}
	change, err := s.setAdmission(t.Context(), raw)
	if err != nil || change.apply != nil {
		t.Fatalf("loading legacy settings should leave storage untouched: %v", err)
	}

	// Save an edited binding, then read the stored document with both schemas.
	edited := strings.Replace(got, "fixture-pool", "changed-pool", 1)
	change, err = s.setAdmission(t.Context(), json.RawMessage(edited))
	if err != nil || change.apply == nil {
		t.Fatalf("edit quota settings: %v", err)
	}
	if _, err := change.apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	var prior struct {
		Groups []json.RawMessage `json:"launcher_groups"`
	}
	if found, err := st.Setting(t.Context(), admissionSettingsKey, &prior); err != nil || !found || len(prior.Groups) != 0 {
		t.Fatalf("a rollback would read capless launcher groups: %+v, %v", prior, err)
	}
	saved := s.admissionSettings(t.Context())
	if len(saved.QuotaGroups) != 1 || saved.QuotaGroups[0].QuotaPool.Source != "changed-pool" {
		t.Fatalf("saved gateway bindings = %+v", saved)
	}
}
