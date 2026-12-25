package osproc

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// IsClaudeCommand: the command line runs Claude Code — its native binary, or its script under node / bun.
func IsClaudeCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	switch ProgramName(argv[0]) {
	case "claude":
		return true
	case "node", "bun":
		return len(argv) > 1 && strings.Contains(argv[1], "claude")
	}
	return false
}

// PaneEnvRE finds a host's pane variable (host.PaneEnv) in a process's environment, NUL- (Linux) or space-separated
// (ps -E).
func PaneEnvRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[\x00\s])` + regexp.QuoteMeta(name) + `=([^\x00\s]+)`)
}

// ProgramName is the command name used by process scanners.
func ProgramName(argv0 string) string {
	name := filepath.Base(argv0)
	if runtime.GOOS == "windows" {
		return strings.TrimSuffix(strings.ToLower(name), ".exe")
	}
	return name
}
