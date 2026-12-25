package profile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/tomltext"
)

// codexProfileKey matches a line that selects a Codex profile (`profile = "…"`, quoted or not), in any table.
var codexProfileKey = lazyre.New(`(?m)^[ \t]*"?profile"?[ \t]*=`)

// EffortCommand selects a direct CLI that can inherit its configured effort.
func EffortCommand(argv []string) ([]string, bool) {
	words := argv
	for len(words) > 0 && shellcmd.AssignRe.MatchString(words[0]) {
		key, _, _ := strings.Cut(words[0], "=")
		switch key {
		case "CODEX_HOME", "HOME", "ZDOTDIR", "SHELL", "PATH", "PWD":
			// These can change which config, executable or shell startup files the pane reads.
			return nil, false
		}
		words = words[1:]
	}
	if len(words) == 0 || filepath.Base(words[0]) != "codex" || OnRemote(words) || OwnProcess(words) != "" {
		return nil, false
	}
	return words, true
}

// MatchesInheritedEffort verifies the native config layers that could
// choose a different effort before the host resolves the executable.
func MatchesInheritedEffort(configPath, home, cwd, effort string) bool {
	b, err := os.ReadFile(configPath)
	if err != nil || codexProfileKey.Match(b) || bytes.Contains(b, []byte("project_root_markers")) {
		return false
	}
	if v, _ := tomltext.TopLevel(string(b))["model_reasoning_effort"].(string); v != effort {
		return false
	}
	dirs := []string{cwd}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil && resolved != cwd {
		dirs = append(dirs, resolved) // Codex walks up from the directory as the shell resolved it
	}
	for _, dir := range dirs {
		if !noProjectEffort(home, dir) {
			return false
		}
	}
	return true
}

const UnshadowedExecutableProbe = `
if [ -n "${ZSH_VERSION-}" ]; then
  (( $+functions[codex] )) && exit 0
  p=$(whence -p codex) || exit 0
elif [ -n "${BASH_VERSION-}" ]; then
  builtin declare -F codex >/dev/null && exit 0
  p=$(type -P codex) || exit 0
else
  exit 0
fi
printf '\001persona-codex-unshadowed\001%s\001' "$p"
`

func UnshadowedExecutable(out []byte) (string, bool) {
	_, found, ok := bytes.Cut(out, []byte("\x01persona-codex-unshadowed\x01"))
	if !ok {
		return "", false
	}
	found, _, ok = bytes.Cut(found, []byte("\x01"))
	return string(found), ok
}

// noProjectEffort: none of the project configs Codex may read for dir names an effort or a profile. Codex reads
// .codex/config.toml in dir and each directory above it up to the project's root, the nearest one holding a .git,
// leaving out the Codex home's own folder (codex-rs config/src/loader/mod.rs, discover_project_layers). Without a
// root Codex reads dir's alone; this then looks at every directory above too, which can only keep the flag more
// often. A file that cannot be read counts as naming one.
func noProjectEffort(home, dir string) bool {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if dot := filepath.Join(d, ".codex"); !filemeta.SamePath(dot, home) {
			b, err := os.ReadFile(filepath.Join(dot, "config.toml"))
			switch {
			case err == nil && (bytes.Contains(b, []byte("model_reasoning_effort")) || codexProfileKey.Match(b)):
				return false
			case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
				return false
			}
		}
		if IsProjectRoot(d) || filepath.Dir(d) == d {
			return true
		}
	}
}
