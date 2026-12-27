package launchpolicy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

func TestBindMessagesIsolation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "harness-homes", "example")
	projects := filepath.Join(dir, "projects")
	if err := os.MkdirAll(projects, 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]policy{"wrapped": {Env: map[string]string{"CLAUDE_CONFIG_DIR": dir}}})
	if err := os.WriteFile(filepath.Join(root, Filename), raw, 0600); err != nil {
		t.Fatal(err)
	}
	models := []proto.ProviderModel{{ID: "long", ContextWindow: 936000, MaxOutputTokens: 32000}, {ID: "wide", ContextWindow: 1000000, MaxOutputTokens: 64000}}
	env := []string{"CLAUDE_CONFIG_DIR=other", "ANTHROPIC_MODEL=wrong", "CLAUDE_CODE_MAX_OUTPUT_TOKENS=32000"}
	if err := BindMessages(root, "wrapped", "wide", models, &env); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"CLAUDE_CONFIG_DIR=" + dir, "ANTHROPIC_MODEL=wide", "CLAUDE_CODE_SUBAGENT_MODEL=wide", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "ENABLE_TOOL_SEARCH=0", "CLAUDE_CODE_MAX_OUTPUT_TOKENS=64000", "CLAUDE_CODE_AUTO_COMPACT_WINDOW=1000000"} {
		if !slices.Contains(env, expected) {
			t.Error(expected)
		}
	}
	set := harness.MessagesContext().CallerEnvironment([]string{"--autocompact", "900000", "--", "--autocompact=100000"}, env)
	if got := shellcmd.EnvValue(set, "CLAUDE_CODE_AUTO_COMPACT_WINDOW"); got != "900000" {
		t.Fatalf("wrapper's default defeated the bound compact window: %s", got)
	}
	if got := shellcmd.EnvValue(set, "CLAUDE_CODE_MAX_CONTEXT_TOKENS"); got != "1000000" {
		t.Fatalf("compact override changed the model capacity: %s", got)
	}
	if slices.Contains(env, "CLAUDE_CONFIG_DIR=other") || BindMessages(root, "wrapped", "unknown", models, &env) == nil || BindMessages(root, "other", "wide", models, &env) == nil {
		t.Fatal("unsafe isolation")
	}
	if err := os.Remove(projects); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), projects); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := ClaudeDirectory(root, "wrapped"); err == nil {
		t.Fatal("shared projects accepted")
	}
}
