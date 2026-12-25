package node

import (
	"path/filepath"
	"slices"
	"testing"
)

// The plugin goes into the user's ~/.claude and the directory the node's environment names, never a profile of
// Persona's own under its data directory.
func TestClaudePluginDirs(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "home", "me")
	data := filepath.Join(home, ".persona")
	def := filepath.Join(home, ".claude")
	for _, c := range []struct {
		env  string
		want []string
	}{
		{"", []string{def}},
		{filepath.Join(home, "work-claude"), []string{def, filepath.Join(home, "work-claude")}},
		{"~/other", []string{def, filepath.Join(home, "other")}},
		{filepath.Join(data, "profiles", "x"), []string{def}},
		{data, []string{def}},
	} {
		if got := claudePluginDirs(home, data, c.env); !slices.Equal(got, c.want) {
			t.Errorf("env %q: %v, want %v", c.env, got, c.want)
		}
	}
}
