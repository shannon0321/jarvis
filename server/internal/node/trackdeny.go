package node

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/filemeta"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

// trackDenyRules are the permission rules that keep an assistant conversation off the files of the spaces it is not
// in (#3282): the tracks the manager names (assistant.prepare deny_dirs),
// each with its Claude project directories (auto memory, transcripts). Deny rules hold over any allow rule: "Always
// allow in this session" and bypassPermissions included. A conversation in a space is never denied its own. Bash is not
// covered: a command can name a path any way it likes (the issue says what would).
func (n *Node) trackDenyRules(cwd string) []string {
	if cwd == "" {
		return nil
	}
	var dirs []string
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	// The tracks the managers name (assistant.prepare deny_dirs): every one but the conversation's own (also when it
	// is reached another way, as through a symlinked home).
	for _, d := range namedDenyDirs() {
		if filepath.Clean(d) == filepath.Clean(cwd) || filemeta.SamePath(d, cwd) {
			continue
		}
		add(filepath.Clean(d))
		if real, err := filepath.EvalSymlinks(d); err == nil {
			add(real) // Claude names a project after the directory as it resolved it
		}
	}
	paths := slices.Clone(dirs)
	for _, root := range n.projectDirs() {
		for _, d := range dirs {
			paths = append(paths, filepath.Join(root, nonAlnum.ReplaceAllString(d, "-")))
		}
	}
	var rules []string
	for _, p := range paths {
		p = filepath.ToSlash(p)
		if p[0] != '/' {
			p = "/" + p // a Windows drive path
		}
		for _, tool := range []string{"Read", "Edit"} { // Read covers the reading tools, Edit the writing ones
			rules = append(rules, tool+"(/"+p+"/**)")
		}
	}
	return rules
}

// denyDir is one track directory a manager denies its other conversations (assistant.prepare deny_dirs): relative to
// HOME, as assistant.prepare's dir, with its track's slug.
type denyDir struct {
	Dir   string `json:"dir"`
	Track string `json:"track"`
}

// setDenyDirs keeps the track directories the manager names on preparing its directory source, in place of what it
// named there before: the node then denies them to the manager's other conversations (trackDenyRules) and tells a
// conversation in one as that track's (identity.SpaceAt: a track's directory is data, never told from its path).
// One that names no directory below the state directory (an absolute path, "..", the state directory itself) or no
// valid track is dropped.
func (n *Node) setDenyDirs(source string, list []denyDir) {
	dirs := map[string]string{}
	for _, d := range list {
		sub, ok := compat.StateSubpath(filepath.ToSlash(d.Dir))
		if !ok || sub == "" || filepath.IsAbs(d.Dir) || strings.Contains(d.Dir, "..") || !identity.ValidTrackSlug(d.Track) {
			continue
		}
		dirs[filepath.Clean(n.assistantDirOf(d.Dir))] = d.Track
	}
	identity.SetTrackDirs(source, dirs)
}

// namedDenyDirs are the track directories the managers named (setDenyDirs), as absolute paths.
func namedDenyDirs() []string {
	var out []string
	for dir := range identity.TrackDirs() {
		out = append(out, dir)
	}
	slices.Sort(out)
	return out
}

// sameDir: a and b are the same directory (as they resolve), or the same path when either cannot be read.
