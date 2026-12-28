package profile

import (
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const DefaultSelection = "default"

// Directory resolves the profile on disk. The default selection names the
// unset-directory mode, whose projects are still stored under .claude.
func Directory(home, selection string) string {
	if selection == DefaultSelection {
		return filepath.Join(home, ".claude")
	}
	return proto.ExpandHome(selection, home)
}

func NormalizeSelection(home, selection string) (string, bool) {
	if selection == DefaultSelection {
		return selection, true
	}
	dir := Directory(home, selection)
	if !filepath.IsAbs(dir) {
		return "", false
	}
	return filepath.Clean(dir), true
}

// AbsoluteDirectory reads a configured directory value, with empty or relative
// values treated as unknown.
func AbsoluteDirectory(home, value string) (string, bool) {
	dir := proto.ExpandHome(strings.TrimSpace(value), home)
	if dir == "" || !filepath.IsAbs(dir) {
		return "", false
	}
	return filepath.Clean(dir), true
}

// DirectoryInstructions are the flags and the environment entry that make a start in dir read dir's CLAUDE.md and what
// it imports. Claude Code finds them by itself only with the project setting source, which a launcher can leave out
// (--setting-sources user); with the entry it reads those of every added directory, whatever the sources. dir goes
// resolved, as Claude Code names its own working directory: it reads a path once, so a start that finds the files both
// ways has them once. Not --append-system-prompt: a resumed conversation keeps the text it was first given.
func DirectoryInstructions(dir string) (flags []string, env string) {
	return []string{"--add-dir", pathutil.Real(dir)}, "CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1"
}

func SameSelection(a, b string) bool {
	if a == DefaultSelection || b == DefaultSelection {
		return a == b
	}
	return sameProfilePath(a, b)
}

func sameProfilePath(a, b string) bool {
	return pathutil.Real(filepath.Clean(a)) == pathutil.Real(filepath.Clean(b))
}

// LauncherSelection interprets the native environment after the host has
// identified any machine-level assignment included in the launcher probe.
func LauncherSelection(home, launcher string, env map[string]string, machineDir *string) string {
	dir, set := env["CLAUDE_CONFIG_DIR"]
	if !set || launcher == "claude" && machineDir != nil && proto.ExpandHome(*machineDir, home) == dir {
		return ""
	}
	if dir == "" {
		return DefaultSelection
	}
	return dir
}

const LegacySelectionProbe = `printf '\n__PERSONA_LEGACY_PROFILE__%s\n' "$CLAUDE_CONFIG_DIR"`

func LegacySelection(home, dir string, probeOutput []byte) string {
	for _, line := range strings.Split(string(probeOutput), "\n") {
		if value, ok := strings.CutPrefix(line, "__PERSONA_LEGACY_PROFILE__"); ok {
			dir = value
		}
	}
	if dir == "" {
		return DefaultSelection
	}
	return proto.ExpandHome(dir, home)
}

// ProjectCopy returns the same Claude project and transcript name in another profile.
func ProjectCopy(profileDir, transcript string) string {
	return filepath.Join(profileDir, "projects", filepath.Base(filepath.Dir(transcript)), filepath.Base(transcript))
}

// FollowsNewerCopy reports whether the recorded directory lacks the newest
// transcript. An active process and an equal modification time keep a present copy.
func FollowsNewerCopy(home, selected, transcript string, running bool) bool {
	if filepath.Base(filepath.Dir(filepath.Dir(transcript))) != "projects" {
		return false
	}
	copy := ProjectCopy(Directory(home, selected), transcript)
	return selected == "" || !filemeta.Exists(copy) || !running && !HoldsNewestCopy(copy, transcript)
}

// TranscriptSelection recognizes the profile that owns a native projects
// directory, including projects linked into the user's legacy profile.
func TranscriptSelection(home, transcript, legacy string) string {
	projects := filepath.Dir(filepath.Dir(transcript))
	if sameProfilePath(projects, filepath.Join(Directory(home, legacy), "projects")) {
		return legacy
	}
	dir := filepath.Dir(projects)
	if sameProfilePath(dir, filepath.Join(home, ".claude")) {
		return DefaultSelection
	}
	return dir
}

// PrivateDirectory checks that the profile lies below the managed profile root
// and resolves to none of the caller's user-owned profile directories.
func PrivateDirectory(root, dir string, userDirs ...string) bool {
	if dir == "" {
		return false
	}
	real := pathutil.Real(filepath.Clean(dir))
	realRoot := pathutil.Real(filepath.Clean(root))
	rel, err := filepath.Rel(realRoot, real)
	if err != nil || realRoot == real || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	for _, own := range userDirs {
		if sameProfilePath(dir, own) {
			return false
		}
	}
	return true
}
