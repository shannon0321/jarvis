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
}

// A non-positive line is refused before any approval card: the positiveOr* fallback must not silently ignore it.
func TestAdmissionSettingRejectsNonPositiveLines(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	bad := []string{
		`{"direction_cap":0}`,
		`{"direction_cap_by_project":{"p":-2}}`,
		`{"machines":{"m1":{"max_claude_procs":0}}}`,
	}
	for _, v := range bad {
		r := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "mac", SessionID: "main-1",
			Arguments: json.RawMessage(`{"action":"set","key":"assistant.admission","value":` + v + `}`)})
		if !r.IsError || !strings.Contains(r.Content[0].Text, "positive") {
			t.Fatalf("value %s must be refused as non-positive, got %q", v, r.Content[0].Text)
		}
	}
}
