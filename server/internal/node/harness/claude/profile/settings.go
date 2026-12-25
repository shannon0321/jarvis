package profile

import (
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var defaultEfforts = []string{"auto", "low", "medium", "high", "xhigh"}

// SupportsDefaultEffort reports whether settings.json applies this default.
func SupportsDefaultEffort(effort string) bool {
	return effort != "auto" && slices.Contains(defaultEfforts, effort)
}

var claudeSettings = []harness.Setting{
	{Key: "awaySummaryEnabled", Title: "回来时先说进展", Detail: "离开 5 分钟以上再回来时，Claude 先简单说说这段时间做了什么", Type: "bool", Default: true},
	{Key: "alwaysThinkingEnabled", Title: "每次都先想清楚", Detail: "每次回答前都先仔细想一想，更准，但更慢、更费额度", Type: "bool", Default: false},
	{Key: "enableWorkflows", Title: "动态工作流", Detail: "允许 Claude 一次安排好几个 Agent 一起干活，开 ultracode 要先打开它。不设时由账号方案决定，组织策略也可能不让用", Type: "bool", Default: nil},
	// settings.json accepts only low through xhigh; max belongs to session controls.
	// "auto" removes the key so Claude Code uses the model's default.
	{Key: "effortLevel", Type: "enum", Options: defaultEfforts, Default: "auto"},
	// The mode a session starts in when nothing picks one: the Agents page's "Follow" and a planned task the assistant
	// left unset (the hub reads it for the plan card, assistant/tasks_permission.go, #3026).
	{Key: proto.ClaudeDefaultModeSetting, Type: "enum", Options: proto.PermissionModes, Default: "default"},
	{Key: "language", Title: "回复语言", Detail: "Claude 回答用哪种语言，比如「中文」", Type: "string", Default: ""},
	{Key: "promptSuggestionEnabled", Title: "猜你下一句", Detail: "在输入框里先替你写出可能要说的下一句", Type: "bool", Default: true},
	{Key: "spinnerTipsEnabled", Title: "等待时的小提示", Detail: "Claude 干活时，在终端底部显示使用小技巧", Type: "bool", Default: true},
	{Key: "prefersReducedMotion", Title: "减少动画", Detail: "终端里少放动画", Type: "bool", Default: false},
	{Key: "autoUpdatesChannel", Title: "更新渠道", Detail: "Claude Code 自己更新时，装最新版还是稳定版", Type: "enum", Options: []string{"latest", "stable"}, Default: "latest"},
}

// Settings returns the editable options with their current values.
func Settings(path string, lang i18n.Lang) ([]harness.Setting, error) {
	raw, err := harness.ReadSettings(path)
	if err != nil {
		return nil, err
	}
	out := make([]harness.Setting, len(claudeSettings))
	for i, s := range claudeSettings {
		s.Value = harness.SettingValue(raw, s.Key)
		if s.Key == proto.ClaudeDefaultModeSetting {
			s.Title = i18n.T(lang, "claude-settings.default_mode_title")
			s.Detail = i18n.T(lang, "claude-settings.default_mode_detail")
		}
		if s.Key == "effortLevel" {
			s.Title = i18n.T(lang, "claude-settings.effort_title")
			s.Detail = i18n.T(lang, "claude-settings.effort_detail")
			if value, ok := s.Value.(string); ok && value == "max" {
				// Reading must not rewrite the file or present an ignored default as applied.
				s.Value = nil
				s.IgnoredValue = value
				s.Detail = i18n.T(lang, "claude-settings.effort_max_ignored")
			}
		}
		out[i] = s
	}
	return out, nil
}

// SetSetting validates and writes one option (value nil removes it, i.e. back to the default).
func SetSetting(paths []string, key string, value any) error {
	var def *harness.Setting
	for i := range claudeSettings {
		if claudeSettings[i].Key == key {
			def = &claudeSettings[i]
		}
	}
	if def == nil {
		return fmt.Errorf("setting %q is not editable from the app", key)
	}
	if value != nil {
		switch def.Type {
		case "bool":
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s must be true or false", key)
			}
		case "enum":
			s, _ := value.(string)
			valid := false
			for _, o := range def.Options {
				valid = valid || o == s
			}
			if !valid {
				return fmt.Errorf("%s must be one of %v", key, def.Options)
			}
		case "string":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s must be a string", key)
			}
		}
	}
	if key == "effortLevel" && value == "auto" {
		value = nil
	}
	for _, path := range paths {
		if err := harness.SetJSONSetting(path, key, value); err != nil {
			return err
		}
	}
	return nil
}
