package desktop

import (
	"cmp"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

func WorkdirSlug(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	slug := ""
	for _, w := range words {
		next := w
		if slug != "" {
			next = slug + "-" + w
		}
		if len(next) > 40 {
			break
		}
		slug = next
	}
	return cmp.Or(slug, "chat")
}

// startCodexAppChat runs `codex app-server` (stdio, JSON lines) in dir for home, starts a thread there and names it
// title, which writes it, then ends the app-server. It never starts a turn.
// NodeBin is the interpreter directory for the official npm launcher when the service has no node on PATH.
// npm links bin/codex to the script, which uses /usr/bin/env node rather than an absolute interpreter path.
func NodeBin(cli string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	if _, err := exec.LookPath("node"); err == nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(cli)
	if err != nil {
		return ""
	}
	prefix, ok := strings.CutSuffix(real, "/lib/node_modules/@openai/codex/bin/codex.js")
	if !ok || !filepath.IsAbs(prefix) {
		return ""
	}
	bin := filepath.Join(prefix, "bin")
	if _, err := exec.LookPath(filepath.Join(bin, "node")); err != nil {
		return ""
	}
	return bin
}
