package node

import (
	"os"
	"path/filepath"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
)

func claudePolicyPaths(profile string) []string {
	return claudeprofile.PolicyPaths(profile, os.Getenv("ProgramFiles"), claudeManagedSettings, claudeManagedSettingsDirs)
}

// claudeManagedSettingsFiles are the managed-settings.json files an administrator's Claude Code policy may be in
// (Linux and WSL, macOS, Windows: claudePolicyPaths' file-based ones), each with its managed-settings.d beside it.
// A variable for the tests.
var claudeManagedSettingsFiles = func() []string {
	files := append([]string{"/etc/claude-code/managed-settings.json"}, claudeManagedSettings...)
	if programFiles := os.Getenv("ProgramFiles"); programFiles != "" {
		files = append(files, filepath.Join(programFiles, "ClaudeCode", "managed-settings.json"))
	}
	return files
}

func claudeManagedEnvLayers() []string {
	return claudeprofile.ManagedEnvLayers(claudeManagedSettingsFiles())
}
