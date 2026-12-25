package agy

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

//go:embed native_model_providers.txt
var nativeModelProviders string

func settingDefinitions() []harness.Setting {
	return []harness.Setting{
		{Key: "model", Title: i18n.T(i18n.Default, "agy-settings.model_title"), Detail: i18n.T(i18n.Default, "agy-settings.model_detail"), Type: "string", Default: ""},
		{Key: "contextWindow", Title: i18n.T(i18n.Default, "agy-settings.context_window_title"), Detail: i18n.T(i18n.Default, "agy-settings.context_window_detail"), Type: "enum", Options: []string{"", "256K", "512K", "900K"}, Default: ""},
		{Key: "agentMode", Title: i18n.T(i18n.Default, "agy-settings.agent_mode_title"), Detail: i18n.T(i18n.Default, "agy-settings.agent_mode_detail"), Type: "enum", Options: []string{"default", "accept-edits", "auto", "plan"}, Default: "default"},
		{Key: "toolPermission", Title: i18n.T(i18n.Default, "agy-settings.tool_permission_title"), Detail: i18n.T(i18n.Default, "agy-settings.tool_permission_detail"), Type: "enum", Options: []string{"ask", "request-review", "proceed-in-sandbox", "always-proceed", "strict"}, Default: "ask"},
		{Key: "allowNonWorkspaceAccess", Title: i18n.T(i18n.Default, "agy-settings.allow_non_workspace_access_title"), Detail: i18n.T(i18n.Default, "agy-settings.allow_non_workspace_access_detail"), Type: "bool", Default: false},
		{Key: "artifactReviewPolicy", Title: i18n.T(i18n.Default, "agy-settings.artifact_review_policy_title"), Detail: i18n.T(i18n.Default, "agy-settings.artifact_review_policy_detail"), Type: "enum", Options: []string{"asks-for-review", "agent-decides", "always-proceed"}, Default: "asks-for-review"},
		{Key: "enableTerminalSandbox", Title: i18n.T(i18n.Default, "agy-settings.enable_terminal_sandbox_title"), Detail: i18n.T(i18n.Default, "agy-settings.enable_terminal_sandbox_detail"), Type: "bool", Default: false},
		{Key: "modelProvider", Title: i18n.T(i18n.Default, "agy-settings.model_provider_title"), Detail: i18n.T(i18n.Default, "agy-settings.model_provider_detail"), Type: "enum", Options: strings.Fields(nativeModelProviders), Default: "oauth"},
		{Key: "showFeedbackSurvey", Title: i18n.T(i18n.Default, "agy-settings.show_feedback_survey_title"), Detail: i18n.T(i18n.Default, "agy-settings.show_feedback_survey_detail"), Type: "bool", Default: true},
	}
}

// ConfigPath resolves the CLI's editable native settings file.
func ConfigPath(dataRoot string) string {
	return harness.ConfigTarget(filepath.Join(dataRoot, "settings.json"))
}

func Settings(path string, models []proto.AgentModel) ([]harness.Setting, error) {
	raw, err := harness.ReadSettings(path)
	if err != nil {
		return nil, err
	}
	definitions := settingDefinitions()
	out := make([]harness.Setting, len(definitions))
	for i, s := range definitions {
		s.Value = raw[s.Key]
		if s.Key == "model" {
			if len(models) > 0 {
				s.Type = "enum"
				for _, model := range models {
					s.Options = append(s.Options, model.Name)
				}
				if value, ok := s.Value.(string); ok && !slices.Contains(s.Options, value) {
					s.Options = append(s.Options, value)
				}
			}
		}
		out[i] = s
	}
	return out, nil
}

func SetSetting(path, key string, value any) error {
	if key == "agentMode" && value == "bypassPermissions" {
		value = "auto" // older clients used Persona's permission name in the native settings field
	}
	definitions := settingDefinitions()
	var def *harness.Setting
	for i := range definitions {
		if definitions[i].Key == key {
			def = &definitions[i]
		}
	}
	if def == nil {
		return fmt.Errorf("setting %q is not editable from the app", key)
	}
	if err := harness.ValidateSetting(*def, value); err != nil {
		return err
	}
	if (key == "modelProvider" && value == "oauth") || (key == "contextWindow" && value == "") {
		value = nil
	}
	return harness.SetJSONSetting(path, key, value)
}
