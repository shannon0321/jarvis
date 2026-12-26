package machine

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

const (
	toolchainMaxOutputBytes = 8 << 10
	toolchainMaxNoteLen     = 160
)

type toolchainSpec struct {
	id       string
	category string // "core" | "agent"
	cmds     []string
	args     []string
	version  *lazyre.Regexp
}

var (
	toolchainDottedRe = lazyre.New(`v?(\d+(?:\.\d+)+)`)
	toolchainGoRe     = lazyre.New(`go(\d+(?:\.\d+)+)`)
)

var coreToolchainSpecs = []toolchainSpec{
	{id: "git", category: "core", cmds: []string{"git"}, args: []string{"--version"}},
	{id: "go", category: "core", cmds: []string{"go"}, args: []string{"version"}, version: toolchainGoRe},
	{id: "node", category: "core", cmds: []string{"node"}, args: []string{"--version"}},
	{id: "npm", category: "core", cmds: []string{"npm"}, args: []string{"--version"}},
	{id: "pnpm", category: "core", cmds: []string{"pnpm"}, args: []string{"--version"}},
	{id: "python3", category: "core", cmds: []string{"python3"}, args: []string{"--version"}},
	{id: "gh", category: "core", cmds: []string{"gh"}, args: []string{"--version"}},
	{id: "docker", category: "core", cmds: []string{"docker"}, args: []string{"--version"}},
	{id: "pg_dump", category: "core", cmds: []string{"pg_dump"}, args: []string{"--version"}},
	{id: "psql", category: "core", cmds: []string{"psql"}, args: []string{"--version"}},
}

var agentToolchainSpecs = []toolchainSpec{
	{id: "claude", category: "agent", cmds: []string{"claude"}, args: []string{"--version"}},
	{id: "codex", category: "agent", cmds: []string{"codex"}, args: []string{"--version"}},
	{id: "agy", category: "agent", cmds: []string{"agy"}, args: []string{"--version"}},
	{id: "omp", category: "agent", cmds: []string{"omp"}, args: []string{"--version"}},
}

var toolchainMacShims = map[string]bool{
	"git":     true,
	"python3": true,
}

func toolchainHasMacDevDir(ctx context.Context, deps toolchainDeps, probeEnv []string) bool {
	if deps.goos != "darwin" {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
	defer cancel()
	out, err := deps.run(cctx, probeEnv, "/usr/bin/xcode-select", "-p")
	if err != nil {
		return false
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return false
	}
	_, err = deps.stat(dir)
	return err == nil
}

// Fill every slot before launching probes so a skipped probe still has an ID and status.
func timedOutToolchainEntries(specs []toolchainSpec) []proto.ToolchainEntry {
	entries := make([]proto.ToolchainEntry, len(specs))
	for i, spec := range specs {
		entries[i] = timedOutToolchainEntry(spec)
	}
	return entries
}

func timedOutToolchainEntry(spec toolchainSpec) proto.ToolchainEntry {
	return proto.ToolchainEntry{
		ID:       spec.id,
		Category: spec.category,
		Status:   "error",
		Note:     "probe timed out",
	}
}

func probeToolchainEntry(
	ctx context.Context,
	deps toolchainDeps,
	probeEnv []string,
	searchDirs []string,
	spec toolchainSpec,
	hasMacDevDir func() bool,
) proto.ToolchainEntry {
	if ctx.Err() != nil {
		return timedOutToolchainEntry(spec)
	}
	entry := proto.ToolchainEntry{
		ID:       spec.id,
		Category: spec.category,
		Found:    false,
		Status:   "missing",
	}
	var binPath string
	for _, cmd := range spec.cmds {
		if p := deps.lookPathIn(cmd, searchDirs); p != "" {
			binPath = p
			break
		}
	}
	if binPath == "" {
		return entry
	}
	if deps.goos == "darwin" && filepath.Dir(binPath) == "/usr/bin" && toolchainMacShims[filepath.Base(binPath)] {
		if !hasMacDevDir() {
			return entry
		}
	}

	entry.Found = true
	entry.Path = binPath
	entry.Status = "ready"

	if resolved, err := deps.evalSymlinks(binPath); err == nil && resolved != "" {
		entry.ResolvedPath = resolved
		if filepath.Clean(resolved) != filepath.Clean(binPath) {
			entry.Capabilities = appendUnique(entry.Capabilities, "symlink")
		}
	} else {
		entry.ResolvedPath = binPath
	}

	cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
	defer cancel()
	out, err := deps.run(cctx, probeEnv, binPath, spec.args...)
	if err != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			entry.Status = "error"
			entry.Note = "version check timed out"
			return entry
		}
		// Some CLIs print version information even on non-zero exit; parse safely if present.
		if v := extractToolchainVersion(spec.version, out); v != "" {
			entry.Version = v
			return entry
		}
		entry.Status = "error"
		entry.Note = redactToolchainText(firstNonEmptyLine(string(out)))
		if entry.Note == "" {
			entry.Note = "version check failed"
		}
		return entry
	}
	entry.Version = extractToolchainVersion(spec.version, out)
	return entry
}

func runToolchainCmd(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.CombinedOutput()
	if len(out) > toolchainMaxOutputBytes {
		out = out[:toolchainMaxOutputBytes]
	}
	return out, err
}

func extractToolchainVersion(re *lazyre.Regexp, out []byte) string {
	if re == nil {
		re = toolchainDottedRe
	}
	if m := re.FindStringSubmatch(string(out)); len(m) > 1 {
		return m[1]
	}
	return ""
}

// redactToolchainText removes tokens, credentials, and secret-like key/value
// pairs from diagnostic notes and bounds the result length.
func redactToolchainText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = redact.Text(s, redactedPlaceholder)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > toolchainMaxNoteLen {
		s = s[:toolchainMaxNoteLen-1] + "…"
	}
	return s
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
