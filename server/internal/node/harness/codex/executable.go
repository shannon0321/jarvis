package codex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// CLIExecutable: path is the Codex CLI itself, a native executable, or one of the official launchers that only
// exec it: npm's bin/codex.js, or the /bin/sh shim a desktop app bundles in codex-cli/bin, which execs
// ../CodexCLI.app/Contents/MacOS/codex. Leaving that shim out would take every start through it off the shared
// app-server (#4860). Any other script may set its own CODEX_HOME or profile (#10432).
func CLIExecutable(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if osproc.NativeExecutable(real) {
		return true
	}
	if strings.HasSuffix(filepath.ToSlash(real), "/node_modules/@openai/codex/bin/codex.js") {
		return true
	}
	bin := filepath.Dir(real)
	if filepath.Base(real) != "codex" || filepath.Base(bin) != "bin" || filepath.Base(filepath.Dir(bin)) != "codex-cli" {
		return false
	}
	st, err := os.Stat(real)
	if err != nil || st.Size() > 4096 {
		return false
	}
	b, err := os.ReadFile(real)
	return err == nil && bytes.HasPrefix(b, []byte("#!/bin/sh\n")) &&
		bytes.Contains(b, []byte("/../CodexCLI.app/Contents/MacOS/codex\" \"$@\"")) &&
		!bytes.Contains(b, []byte("CODEX_HOME")) && !bytes.Contains(b, []byte("profile")) &&
		osproc.NativeExecutable(filepath.Join(filepath.Dir(bin), "CodexCLI.app", "Contents", "MacOS", "codex"))
}
