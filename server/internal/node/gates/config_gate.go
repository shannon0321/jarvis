package gates

// Persona reads its hook and role files and its launcher files (Dependencies.Guarded) again while it runs, so writing
// one changes what sessions may do with no approval card of its own. A file tool that would write one waits for the
// owner. Shell commands, and what programs do once they run, are outside this gate: it holds the tools that name the
// file they write.

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
)

// Config is the gate over writes to what Persona reads again while it runs.
func (g *Gate) Config(ctx context.Context, in hookwire.Invocation) (hookwire.Decision, error) {
	pass := hookwire.Decision{Action: hookwire.Pass}
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	if tool.ToolKind != "write" && tool.ToolKind != "edit" {
		return pass, nil
	}
	var input struct {
		FilePath     string   `json:"file_path"`
		NotebookPath string   `json:"notebook_path"`
		Path         string   `json:"path"`  // write_file's spelling
		Paths        []string `json:"paths"` // one patch's files
	}
	_ = json.Unmarshal(tool.ToolInput, &input)
	fold := func(p string) string {
		if p = written(p); g.deps.OS == "darwin" || g.deps.OS == "windows" { // their volumes usually take Hooks/ for hooks/
			p = strings.ToLower(p)
		}
		return p
	}
	guarded := func(file string) bool {
		path := pathutil.Resolve(file, in.Session.Cwd, g.deps.Home)
		return path != "" && slices.ContainsFunc(g.deps.Guarded, func(guarded string) bool { return pathutil.Within(fold(guarded), fold(path)) })
	}
	if !slices.ContainsFunc(append([]string{cmp.Or(input.FilePath, input.NotebookPath, input.Path)}, input.Paths...), guarded) {
		return pass, nil
	}
	return hookwire.Decision{Action: hookwire.AskOwner, Reason: i18n.T(i18n.From(ctx), "node-configgate.writes_config")}, nil
}

// written is the file a write to path reaches: links on the way are followed, those to what is not there yet too.
func written(path string) string {
	for range 40 { // the kernel's own limit on a chain of links
		next := followed(path)
		if next == path {
			break
		}
		path = next
	}
	return pathutil.Real(path)
}

// followed is path with its deepest link to something that is not there taken, path itself when it has none.
func followed(path string) string {
	rest := ""
	for q := path; ; q = filepath.Dir(q) {
		if _, err := filepath.EvalSymlinks(q); err == nil {
			return path
		}
		if target, err := os.Readlink(q); err == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(pathutil.Real(filepath.Dir(q)), target)
			}
			return filepath.Join(target, rest)
		}
		if q == filepath.Dir(q) {
			return path
		}
		rest = filepath.Join(filepath.Base(q), rest)
	}
}
