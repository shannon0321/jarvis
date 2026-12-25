package extmgr

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/lark"
)

func TestLarkCLIConnectorOnlyRegistersWhenConfigured(t *testing.T) {
	h := newTestManager(t)
	h.connectors = h.newConnectors(nil)
	h.cfg.Lark = lark.Config{}
	h.registerConnectors()
	if h.connectors.Get("larkcli") != nil {
		t.Fatal("larkcli registered without lark.cli")
	}

	h = newTestManager(t)
	h.connectors = h.newConnectors(nil)
	bin, err := filepath.Abs(filepath.Join("..", "larkcli", "testdata", "fake-lark-cli.sh"))
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.Lark = lark.Config{CLI: &lark.CLIConfig{Bin: bin, Profile: "example"}}
	t.Setenv("LARKCLI_FAKE_SCENARIO", "success")
	h.registerConnectors()
	if h.connectors.Get("larkcli") == nil {
		t.Fatal("larkcli was not registered with lark.cli")
	}
	var found bool
	for _, info := range h.connectors.Infos(context.Background()) {
		if info.ID == "larkcli" {
			found = true
			if info.Status != "ok" || info.Account != "Example User" {
				t.Fatalf("settings connector = %+v", info)
			}
		}
	}
	if !found {
		t.Fatal("larkcli missing from settings connector list")
	}
}

func TestLarkCLIEffectiveProfilePrecedenceAndDefault(t *testing.T) {
	h := newTestManager(t)
	h.cfg.Lark = lark.Config{CLI: &lark.CLIConfig{Bin: "/bin/false", Profile: "explicit"}}
	if got, err := h.resolveLarkCLIProfile(context.Background()); err != nil || got != "explicit" {
		t.Fatalf("explicit profile = %q, %v", got, err)
	}
	h.cfg.Lark.CLI.Profile = ""
	if got, err := h.resolveLarkCLIProfile(context.Background()); err != nil || got != "" {
		t.Fatalf("default profile = %q, %v", got, err)
	}
}

func TestAssistantLarkUsesConfiguredOrDefaultProfile(t *testing.T) {
	h := newTestManager(t)
	h.cfg.Lark = lark.Config{CLI: &lark.CLIConfig{Bin: "/opt/lark/bin/lark-cli", Profile: "work"}}
	got, err := h.AssistantLark(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.CLI == nil || got.CLI.Profile != "work" {
		t.Fatalf("assistant profile = %+v", got.CLI)
	}
}

func TestLarkCLILegacySettingsProfileChoicePrecedence(t *testing.T) {
	h := newTestManager(t)
	h.store = newBotStore()
	h.cfg.Lark = lark.Config{CLI: &lark.CLIConfig{Bin: "/bin/false"}}
	if err := h.store.PutSetting(context.Background(), legacyBotSettingsKey, json.RawMessage(`{"enabled":true,"app_id":"cli_retired","larkcli_profile":"other"}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := h.resolveLarkCLIProfile(context.Background()); err != nil || got != "other" {
		t.Fatalf("chosen profile = %q, %v", got, err)
	}
	h.cfg.Lark.CLI.Profile = "fixed"
	if got, err := h.resolveLarkCLIProfile(context.Background()); err != nil || got != "fixed" {
		t.Fatalf("config profile did not win: %q, %v", got, err)
	}
}
