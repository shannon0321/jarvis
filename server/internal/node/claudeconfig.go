package node

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
)

// claudeSettingsPath is settings.json of the config directory most running claudes use (claudedirs.go).
func (n *Node) claudeSettingsPath() string { return settingsFile(n.primaryClaudeDir()) }

// claudeSettingsPaths: settings.json of every config directory, each file once. A machine setting applies to all of
// them, whichever profile a claude runs with.
func (n *Node) claudeSettingsPaths() []string {
	var out []string
	for _, d := range n.claudeConfigDirs() {
		if p := settingsFile(d); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func settingsFile(dir string) string {
	return harness.ConfigTarget(filepath.Join(dir, "settings.json"))
}

func (n *Node) getClaudeSettings(lang i18n.Lang) ([]harness.Setting, error) {
	return claudeprofile.Settings(n.claudeSettingsPath(), lang)
}

func (n *Node) setClaudeSetting(key string, value any) error {
	return claudeprofile.SetSetting(n.claudeSettingsPaths(), key, value)
}

// agentSettings answers a method of devicewire.AgentSettings: the settings of a CLI's own file that the hub may see and
// change, as they are after the change when it is one.
func (n *Node) agentSettings(method string, params json.RawMessage) (any, error) {
	var a struct {
		Key    string `json:"key"`
		Value  any    `json:"value"`
		Locale string `json:"locale"` // only Claude Code's words have the reader's language
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
	}
	var list func() ([]harness.Setting, error)
	var set func(string, any) error
	switch method {
	case devicewire.MethodClaudeSettings, devicewire.MethodClaudeSettingsSet:
		list, set = func() ([]harness.Setting, error) { return n.getClaudeSettings(i18n.Resolve(a.Locale)) }, n.setClaudeSetting
	case devicewire.MethodCodexSettings, devicewire.MethodCodexSettingsSet:
		list, set = n.getCodexSettings, n.setCodexSetting
	case devicewire.MethodAgySettings, devicewire.MethodAgySettingsSet:
		list, set = n.getAgySettings, n.setAgySetting
	default:
		return nil, fmt.Errorf("unknown method %s", method)
	}
	if strings.HasSuffix(method, ".set") {
		if err := set(a.Key, a.Value); err != nil {
			return nil, err
		}
	}
	settings, err := list()
	return map[string]any{"settings": settings}, err
}
