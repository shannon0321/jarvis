package profile

import (
	"os"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func Environment(base []string, dir string) []string {
	if dir == "" {
		// "default" is Claude's unset directory. Claude takes an empty CLAUDE_CONFIG_DIR as a directory of its own (a
		// resume then finds no conversation), so the variable is removed, not set empty.
		out := make([]string, 0, len(base))
		for _, entry := range base {
			if !strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR=") {
				out = append(out, entry)
			}
		}
		return out
	}
	return identity.Environment(base, "CLAUDE_CONFIG_DIR="+dir)
}

// HoldsNewestCopy reports whether copy exists and is no older than newest.
func HoldsNewestCopy(copy, newest string) bool {
	c, err := os.Stat(copy)
	if err != nil {
		return false
	}
	m, err := os.Stat(newest)
	return err != nil || !m.ModTime().After(c.ModTime())
}

// ShellSetup selects Claude profile dir ("" for "default") for what a script runs next. It comes after the shell's
// startup files, which may name another; "default" is no value at all, not an empty one (Environment).
func ShellSetup(dir string, q func(string) string) string {
	if dir == "" {
		return "unset CLAUDE_CONFIG_DIR; "
	}
	return "export CLAUDE_CONFIG_DIR=" + q(dir) + "; "
}

// StartDirSetup is ShellSetup for a start that selects no profile: the computer's own (claude_start_dir), which only the
// plain launcher takes; "" leaves it to the launcher.
func StartDirSetup(launcher string, startDir *string, home string, q func(string) string) string {
	if launcher != "claude" || startDir == nil || *startDir == "" {
		return ""
	}
	return ShellSetup(proto.ExpandHome(*startDir, home), q)
}
