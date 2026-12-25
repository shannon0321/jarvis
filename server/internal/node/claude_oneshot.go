package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
)

// A program running Claude Code's command line once (`claude -p`: entrypoint "sdk-cli") writes a transcript like any
// session's; a script doing it all day filled the offline list with them and pushed the user's own sessions out of its 80
// (#3828). The offline list leaves out a transcript that is such a run from its first entrypoint to its last (each read
// within oneShotReach of the file's start and end): a session the user had in a terminal and then went on with through
// `claude -p -c`, or the other way round, is listed. So is everything Persona has a hand in: whatever was started under
// its state directory (the assistant's, any manager's, a health space's, a guest's; its path and its resolved one), a
// session the node keeps state for (none is left out while that state still loads), a fork, a kept session. The Agent
// SDKs' runs ("sdk-ts", "sdk-py") are listed: interactive hosts run the user's sessions through them. A host that runs
// the command line itself writes "sdk-cli" like a script (Paseo does): its sessions are listed by the host while it
// lists them, and the ones it no longer lists (archived there) are the transcripts it names as its own
// (runtimeunlisted.go, #4521), which the offline list keeps.
// Codex's one-shot runs are left out the same way (codex_hierarchy.go programRun).

var claudeEntrypoints = claude.NewEntrypoints()

// personaProjectDirs are the names Claude Code gives the projects of sessions started under Persona's state directory —
// its path, and its resolved path when links lead there, with every character but letters and digits as "-" — each
// followed by "-": a prefix of any directory under it.
func (n *Node) personaProjectDirs() []string {
	var out []string
	for _, dir := range []string{identity.DataDir(n.home), filepath.Join(n.home, ".persona"), filepath.Join(n.home, compat.StateDir)} {
		for _, p := range []string{dir, realPath(dir)} {
			if name := nonAlnum.ReplaceAllString(p, "-") + "-"; !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// oneShotRun: the transcript at p (in project directory base) is a program's one-shot run of Claude Code that the offline
// list leaves out (see above).
func (n *Node) oneShotRun(id, base, p string, st os.FileInfo, persona []string) bool {
	for _, prefix := range persona {
		if strings.HasPrefix(base, prefix) {
			return false // started under Persona's state directory
		}
	}
	if n.state != nil {
		if n.state.IsLoading() {
			return false // which sessions the node keeps state for is not known yet
		}
		if _, ok := n.state.Get(id); ok {
			return false // the node started or drove it
		}
	}
	return claudeEntrypoints.OneShot(p, st)
}
