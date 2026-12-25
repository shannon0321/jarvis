package harness

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

const desktopTitleMax = 40

// DesktopLaunchTitle uses the first nonempty prompt line, folding whitespace and limiting its length.
// An empty prompt uses the name of the working directory.
func DesktopLaunchTitle(prompt, dir string) string {
	for line := range strings.SplitSeq(prompt, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > desktopTitleMax {
			line = strings.TrimSpace(string([]rune(line)[:desktopTitleMax])) + "…"
		}
		return line
	}
	return filepath.Base(dir)
}

// DesktopLaunchEnvironment removes inherited profile selectors and variables belonging to the Node's agent launch.
func DesktopLaunchEnvironment(env, omitted []string) []string {
	drop := map[string]bool{"CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true, "ELECTRON_RUN_AS_NODE": true}
	for _, key := range omitted {
		drop[key] = true
	}
	return slices.DeleteFunc(slices.Clone(env), func(assignment string) bool {
		key, _, _ := strings.Cut(assignment, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		return drop[key]
	})
}

// DesktopStartDirectory resolves an explicit start directory (~ expanded), creating it if its parent exists and it is
// not a managed or reserved directory.
func DesktopStartDirectory(home, dir string) (string, error) {
	return ResolveStartDirectory(dir, StartDirectoryOptions{Home: home, CreateDir: true})
}
