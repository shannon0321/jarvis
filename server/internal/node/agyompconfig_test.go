package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAgyLegacyPermissionModeWritesNativeAuto(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", home)
	path := filepath.Join(home, "settings.json")
	initial := `{"agentMode":"bypassPermissions","toolPermission":"always-proceed","custom":{"keep":true}}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	n := &Node{home: home}
	if err := n.setAgySetting("agentMode", "bypassPermissions"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["agentMode"] != "auto" || got["toolPermission"] != "always-proceed" || got["custom"].(map[string]any)["keep"] != true {
		t.Fatalf("unexpected native settings: %s", data)
	}
	settings, err := n.getAgySettings()
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range settings {
		if setting.Key == "agentMode" && (slices.Contains(setting.Options, "bypassPermissions") || setting.Value != "auto") {
			t.Fatalf("unsupported native mode offered: %+v", setting)
		}
	}
}

func TestAgySettingsReadWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	n := &Node{home: home}

	list, err := n.getAgySettings()
	if err != nil {
		t.Fatalf("getAgySettings empty: %v", err)
	}
	if len(list) == 0 {
		t.Fatal("expected agy settings list")
	}

	if err := n.setAgySetting("agentMode", "auto"); err != nil {
		t.Fatalf("setAgySetting agentMode: %v", err)
	}
	if err := n.setAgySetting("toolPermission", "always-proceed"); err != nil {
		t.Fatalf("setAgySetting toolPermission: %v", err)
	}
	if err := n.setAgySetting("allowNonWorkspaceAccess", true); err != nil {
		t.Fatalf("setAgySetting allowNonWorkspaceAccess: %v", err)
	}
	if err := n.setAgySetting("artifactReviewPolicy", "always-proceed"); err != nil {
		t.Fatalf("setAgySetting artifactReviewPolicy: %v", err)
	}
	if err := n.setAgySetting("enableTerminalSandbox", false); err != nil {
		t.Fatalf("setAgySetting enableTerminalSandbox: %v", err)
	}
	if err := n.setAgySetting("showFeedbackSurvey", false); err != nil {
		t.Fatalf("setAgySetting showFeedbackSurvey: %v", err)
	}
	if err := n.setAgySetting("contextWindow", "900K"); err != nil {
		t.Fatalf("setAgySetting contextWindow: %v", err)
	}
	if err := n.setAgySetting("contextWindow", "10M"); err == nil {
		t.Fatal("expected invalid enum error for contextWindow")
	}
	if err := n.setAgySetting("agentMode", "invalid-mode"); err == nil {
		t.Fatal("expected invalid enum error for agentMode")
	}
	if err := n.setAgySetting("artifactReviewPolicy", "invalid-policy"); err == nil {
		t.Fatal("expected invalid enum error for artifactReviewPolicy")
	}
	if err := n.setAgySetting("allowNonWorkspaceAccess", "yes"); err == nil {
		t.Fatal("expected invalid bool error for allowNonWorkspaceAccess")
	}

	list, err = n.getAgySettings()
	if err != nil {
		t.Fatalf("getAgySettings after set: %v", err)
	}
	got := map[string]any{}
	for _, s := range list {
		got[s.Key] = s.Value
	}
	if got["agentMode"] != "auto" || got["toolPermission"] != "always-proceed" || got["allowNonWorkspaceAccess"] != true ||
		got["artifactReviewPolicy"] != "always-proceed" || got["enableTerminalSandbox"] != false || got["showFeedbackSurvey"] != false ||
		got["contextWindow"] != "900K" {
		t.Fatalf("unexpected agy settings values: %#v", got)
	}

	// Empty string resets contextWindow back to model default (removes key).
	if err := n.setAgySetting("contextWindow", ""); err != nil {
		t.Fatalf("setAgySetting contextWindow empty reset: %v", err)
	}
	list, err = n.getAgySettings()
	if err != nil {
		t.Fatalf("getAgySettings after contextWindow reset: %v", err)
	}
	for _, s := range list {
		if s.Key == "contextWindow" {
			if s.Value != nil {
				t.Fatalf("expected contextWindow nil after empty reset, got %#v", s.Value)
			}
			if !slices.Equal(s.Options, []string{"", "256K", "512K", "900K"}) {
				t.Fatalf("unexpected contextWindow options: %v", s.Options)
			}
		}
	}

	// Resetting a key to nil removes it while keeping others.
	if err := n.setAgySetting("agentMode", nil); err != nil {
		t.Fatalf("setAgySetting reset: %v", err)
	}
	list, err = n.getAgySettings()
	if err != nil {
		t.Fatalf("getAgySettings after reset: %v", err)
	}
	for _, s := range list {
		if s.Key == "agentMode" && s.Value != nil {
			t.Fatalf("expected agentMode nil after reset, got %#v", s.Value)
		}
	}
}

func TestAgyModelSettingsUseNativeCatalog(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := paseoEngineHello()
	hello["runtime"], hello["agent"], hello["launcher"] = "agy", "agy", "agy"
	hello["launchers"] = []map[string]any{{"name": "agy", "agent": "agy", "models": []map[string]any{{"id": "future-model", "name": "Future Model"}}}}
	_ = dialRuntime(t, n, hello)
	if err := n.setAgySetting("model", "existing-model"); err != nil {
		t.Fatal(err)
	}
	settings, err := n.getAgySettings()
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range settings {
		if setting.Key == "model" && (setting.Type != "enum" || len(setting.Options) != 2 || setting.Options[0] != "Future Model" || setting.Options[1] != "existing-model" || setting.Default != "") {
			t.Fatalf("native model options: %+v", setting)
		}
	}
}
