package skillscope

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Each adapter describes the user skill folders its CLI reads and how a
// project-scoped conversation excludes them while retaining account access.

// Claude is Claude Code's adapter. Claude Code reads the user's skills from its configuration directory (ConfigDir,
// else $CLAUDE_CONFIG_DIR, else ~/.claude) and, for a conversation directory below the home, from ~/.claude/skills as
// the home's own project folder, even when another configuration directory is in use. Its skillOverrides setting
// turns a skill off by name and nothing else: every name found there goes off except the ones the conversation
// directory's .claude/skills uses.
func Claude(l Layout) Launch {
	config := cmp.Or(l.ConfigDir, l.getenv("CLAUDE_CONFIG_DIR"), under(l.Home, ".claude"))
	own := names(skillsIn(under(l.Cwd, ".claude", "skills")))
	var off []string
	for _, name := range names(skillsIn(under(config, "skills"), under(l.Home, ".claude", "skills"))) {
		if !slices.Contains(own, name) {
			off = append(off, name)
		}
	}
	return Launch{Coverage: Full, Reason: "skillOverrides in the conversation's --settings; a skill added to a user folder after the start comes in at the next start", Off: off}
}

// Codex is the Codex CLI's adapter. Codex reads the user's skills from ~/.agents/skills and <CODEX_HOME>/skills, and
// its bundled system skills from <CODEX_HOME>/skills/.system. Each user skill goes off by its path in skills.config,
// which Codex merges with the user's own entries, and skills.bundled.enabled=false drops the system ones. The
// conversation directory's .agents/skills and the extra roots Persona adds stay.
func Codex(l Layout) Launch {
	home := cmp.Or(l.ConfigDir, l.getenv("CODEX_HOME"), under(l.Home, ".codex"))
	return appServer(l, Full, "skills.config path switches and skills.bundled.enabled=false on the command line",
		under(l.Home, ".agents", "skills"), under(home, "skills"))
}

// Agy confines user skills for project-scoped conversations. On macOS ACP
// uses a private Gemini directory and a private HOME to hide ~/.agents.
// Linux masks the folders in the server's mount namespace.
func Agy(l Layout) Launch {
	switch l.OS {
	case "windows":
		return Launch{Coverage: Full, Reason: "the server's private HOME links none of the user's skill folders"}
	case "darwin":
		return Launch{Coverage: Full, Reason: "the private application directory and home exclude user skills", Mask: []string{under(l.Home, ".agents", "skills")}}
	case "linux":
		var mask []string
		for _, dir := range []string{under(l.Home, ".agents", "skills"), under(l.Home, ".gemini", "config", "skills")} {
			if st, err := os.Stat(dir); err == nil && st.IsDir() && !within(l.Cwd, dir) {
				mask = append(mask, dir)
			}
		}
		return Launch{Coverage: Full, Reason: "the user's skill folders are hidden in the server's mount namespace", Mask: mask}
	}
	return Launch{Coverage: Unsupported, Reason: "Persona runs no Antigravity server on " + cmp.Or(l.OS, "this platform")}
}

// appServer switches off, for a Codex-based CLI, every skill below roots that is not the conversation directory's,
// by its real path, and the CLI's bundled system skills.
func appServer(l Layout, coverage Coverage, reason string, roots ...string) Launch {
	var entries []string
	for _, s := range skillsIn(roots...) {
		entry := "{path=" + tomlString(s.path) + ",enabled=false}"
		if !within(l.Cwd, s.path) && !slices.Contains(entries, entry) {
			entries = append(entries, entry)
		}
	}
	args := []string{"-c", "skills.bundled.enabled=false"}
	if len(entries) > 0 {
		args = append(args, "-c", "skills.config=["+strings.Join(entries, ",")+"]")
	}
	return Launch{Coverage: coverage, Reason: reason, Args: args}
}

// tomlString quotes s as a TOML basic string: a JSON string is one.
func tomlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// under is base joined with elems, "" when base is "" (never a path relative to the node's own directory).
func under(base string, elems ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elems...)...)
}
