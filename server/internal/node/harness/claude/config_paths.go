package claude

import (
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ConfigPaths resolves the on-disk inventory of Claude Code profiles.
type ConfigPaths struct{ Home, Default string }

// Visible deduplicates existing profile paths by their physical directory and applies the block list.
func (p ConfigPaths) Visible(candidates, patterns []string) []string {
	var out, seen []string
	for i, c := range candidates {
		c = proto.ExpandHome(c, p.Home)
		real, err := filepath.EvalSymlinks(c)
		if err != nil {
			continue // missing
		}
		if i > 0 && p.Blocked(c, real, patterns) {
			continue
		}
		if !slices.Contains(seen, real) {
			seen = append(seen, real)
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		out = []string{p.Default}
	}
	return out
}

// ProjectDirectories returns the distinct physical project stores in the visible profiles.
func ProjectDirectories(configs []string) []string {
	var out, seen []string
	for _, d := range configs {
		p := filepath.Join(d, "projects")
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if !slices.Contains(seen, real) {
			seen = append(seen, real)
			out = append(out, p)
		}
	}
	return out
}

// Blocked tests both spellings of a path while exempting the active default profile.
func (p ConfigPaths) Blocked(dir, real string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	def := proto.ExpandHome(p.Default, p.Home)
	if dir = proto.ExpandHome(dir, p.Home); filepath.Clean(dir) == filepath.Clean(def) {
		return false
	}
	if real != "" {
		if defReal, err := filepath.EvalSymlinks(def); err == nil && real == defReal {
			return false
		}
	}
	return proto.ClaudeDirBlocked(dir, p.Home, patterns) || (real != "" && proto.ClaudeDirBlocked(real, p.Home, patterns))
}

// Reportable returns the discovered profiles that the hub may remember.
func (p ConfigPaths) Reportable(found, patterns []string) []string {
	var out []string
	for _, dir := range found {
		real, _ := filepath.EvalSymlinks(proto.ExpandHome(dir, p.Home))
		if !p.Blocked(dir, real, patterns) {
			out = append(out, dir)
		}
	}
	return out
}

// SessionFile finds the newest observed copy of a pid's session file when its config directory is unknown.
func (p ConfigPaths) SessionFile(configs []string, name string) string {
	best, bestT := filepath.Join(p.Default, name), time.Time{}
	for _, dir := range configs {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.ModTime().After(bestT) {
			best, bestT = p, st.ModTime()
		}
	}
	return best
}

// Primary selects the visible profile used by the most running Claude processes.
func (p ConfigPaths) Primary(dirs []string, byPID map[int]string) string {
	count := p.runningByDirectory(byPID)
	best, bestN := dirs[0], -1
	for _, dir := range dirs {
		real, _ := filepath.EvalSymlinks(dir)
		if count[real] > bestN {
			best, bestN = dir, count[real]
		}
	}
	return best
}

// Manifest reports existing Claude profiles and their discovery sources for machine settings.
func (p ConfigPaths) Manifest(found, known, patterns []string, byPID map[int]string) []proto.ClaudeDir {
	cands := append(append([]string{p.Default}, found...), known...)
	running := p.runningByDirectory(byPID)
	var out []proto.ClaudeDir
	var seen []string
	for i, c := range cands {
		real, err := filepath.EvalSymlinks(proto.ExpandHome(c, p.Home))
		if err != nil || slices.Contains(seen, real) {
			continue
		}
		seen = append(seen, real)
		files, _ := filepath.Glob(filepath.Join(real, "projects", "*", "*.jsonl"))
		r := running[real]
		source := "found"
		if i == 0 {
			source = "default"
			r = 0 // claudes without CLAUDE_CONFIG_DIR are not scanned: unknown
		}
		out = append(out, proto.ClaudeDir{Path: c, Default: i == 0, Blocked: i > 0 && p.Blocked(c, real, patterns),
			Source: source, Running: r, Sessions: len(files)})
	}
	return out
}

func (p ConfigPaths) runningByDirectory(byPID map[int]string) map[string]int {
	running := map[string]int{}
	for _, dir := range byPID {
		if real, err := filepath.EvalSymlinks(proto.ExpandHome(dir, p.Home)); err == nil {
			running[real]++
		}
	}
	return running
}
