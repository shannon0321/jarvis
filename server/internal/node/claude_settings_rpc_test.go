package node

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
)

func TestClaudeSettingsRPCLocale(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	n := &Node{home: t.TempDir(), state: newState()}
	for _, method := range []string{"claude.settings", "claude.settings.set"} {
		for _, tc := range []struct {
			locale string
			want   i18n.Lang
		}{
			{"en-US", i18n.En}, {"zh-TW", i18n.ZhHans},
			{"de", i18n.En}, {"", i18n.Default},
		} {
			t.Run(method+"/"+tc.locale, func(t *testing.T) {
				params := map[string]any{"key": "effortLevel", "value": "high"}
				if tc.locale != "" {
					params["locale"] = tc.locale
				}
				raw, err := json.Marshal(params)
				if err != nil {
					t.Fatal(err)
				}
				out, err := n.handle(context.Background(), method, raw)
				if err != nil {
					t.Fatal(err)
				}
				got := out.(map[string]any)["settings"].([]harness.Setting)
				want, err := n.getClaudeSettings(tc.want)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("settings = %+v, want response in %s: %+v", got, tc.want, want)
				}
				if method == "claude.settings.set" {
					for _, setting := range got {
						if setting.Key == "effortLevel" && setting.Value != "high" {
							t.Fatalf("save did not apply: %+v", setting)
						}
					}
				}
			})
		}
	}
}

// Every method that the hub's table asks for is answered: each CLI lists its settings, and one that is set comes back.
// Nothing else calls them, so a search for a caller once found none and they were taken out.
func TestTheNodeAnswersEveryAgentSettingsMethod(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "ANTIGRAVITY_CLI_CONFIG_DIR"} {
		t.Setenv(name, "")
	}
	n := &Node{home: home, state: newState()}
	ask := func(method string, params any) []harness.Setting {
		t.Helper()
		raw, _ := json.Marshal(params)
		out, err := n.handle(t.Context(), method, raw)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return out.(map[string]any)["settings"].([]harness.Setting)
	}
	for _, a := range devicewire.AgentSettings {
		settings := ask(a.List, map[string]any{"locale": i18n.En})
		i := slices.IndexFunc(settings, func(s harness.Setting) bool { return s.Type == "enum" || s.Type == "string" })
		if i < 0 {
			t.Fatalf("%s lists nothing to choose: %+v", a.List, settings)
		}
		value := "example-model"
		if options := settings[i].Options; len(options) > 0 {
			value = options[len(options)-1]
		}
		after := ask(a.Set, map[string]any{"key": settings[i].Key, "value": value, "locale": i18n.En})
		if after[i].Key != settings[i].Key || after[i].Value != value {
			t.Errorf("%s of %s to %q: %+v", a.Set, settings[i].Key, value, after[i])
		}
	}
}
