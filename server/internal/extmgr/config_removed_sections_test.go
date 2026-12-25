package extmgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/lark"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// A hub and manager that ran before the knowledge base, the built-in Feishu bot, mobile push and other removed
// features were cut still have their sections in hub.json, manager.json and settings. The new programs read what is
// left and start cleanly; the removed sections stay in the files, silently ignored.
func TestConfigStartsWithTheSectionsOfRemovedFeatures(t *testing.T) {
	dir := t.TempDir()
	hub := `{"listen":":18999","token":"hub-token","kb":{"dir":"/var/lib/persona/kb","ai":{"model":"m"}},
		"bots":{"feishu":{"enabled":true,"app_id":"cli_legacy_hub","app_secret":"legacy-secret","domain":"feishu"}},
		"apns":{"team":"T","key_id":"K"},"push_relay":{"url":"https://relay.example.com"},"health":{"enabled":true},
		"watch":{"complication":true},"recordings":{"days":14},"google":{"proxy":"http://stale-mail.example:3128"}}`
	if err := os.WriteFile(filepath.Join(dir, "hub.json"), []byte(hub), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "managers", "assistant", "manager.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := `{"google":{"proxy":"socks5://mail.example:1080"},"kb":{"dir":"/var/lib/persona/kb","ai":{"model":"m"},"selection":{"kinds":["chats"]}},
		"bots":{"feishu":{"enabled":true,"app_id":"cli_legacy_mgr","app_secret":"legacy-secret","domain":"lark","features":{"main":true,"cards":true}}},
		"meeting":{"minutes":true},"assistant":{"owner":"Example","kb_enabled":true,"health_space":"on"},
		"` + managerconf.MarkerKey + `":{"keys":["kb","google","bots"],"at":"2026-10-01T00:00:00Z","backups":{"kb":"hub.json.before-manager-json-x"}}}`
	if err := os.WriteFile(file, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := managerconf.MoveExcept(dir, file, nil); err != nil {
		t.Fatalf("the move with the old marker: %v", err)
	}
	cfg, err := LoadConfig(dir, file)
	if err != nil {
		t.Fatalf("a manager with the sections of removed features: %v", err)
	}
	if cfg.Token != "hub-token" || cfg.Listen != ":18999" || cfg.Google.Proxy != "socks5://mail.example:1080" {
		t.Fatalf("what is left is read: %+v", cfg)
	}
	if len(cfg.warnings) != 0 {
		t.Fatalf("the removed sections warned: %v", cfg.warnings)
	}

	// Also verify a manager whose database still holds a legacy "bots.feishu" settings record starts and ignores
	// retired bot fields without error or panic, while preserving any saved larkcli_profile choice.
	st := newBotStore()
	legacySettings := json.RawMessage(`{"enabled":true,"app_id":"cli_legacy","secret_enc":"stale-sealed","domain":"feishu","owner":{"open_id":"ou_old","chat_id":"oc_old"},"features":{"main":true,"cards":true,"pushes":true},"topic_chats":[{"chat_id":"oc_topic","home":true}],"larkcli_profile":"saved-cli"}`)
	if err := st.PutSetting(context.Background(), legacyBotSettingsKey, legacySettings); err != nil {
		t.Fatal(err)
	}
	cfg.Lark = lark.Config{CLI: &lark.CLIConfig{Bin: "/bin/false"}}
	mgr := New(Options{Dir: dir, Config: cfg, Store: st})
	if got, err := mgr.resolveLarkCLIProfile(context.Background()); err != nil || got != "saved-cli" {
		t.Fatalf("legacy settings larkcli_profile = %q, %v, want saved-cli", got, err)
	}
	if ids := mgr.botIdentities(); len(ids) != 0 {
		t.Fatalf("retired feishu bot reported in identities: %+v", ids)
	}
}
