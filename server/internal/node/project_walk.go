package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/inventory"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// projectTranscripts lists what globProjects("*", "*.jsonl"), globProjects("*", "*", "subagents", "*.jsonl") and
// globProjects("*", "*", "subagents", "workflows", "*", "agent-*.jsonl") list, in the same order: every projects
// directory's transcripts, then every one's subagent transcripts, then the transcripts of its workflow runs' agents
// (workflows.go; the usage meter missed them until #9255). The usage meter asks for them every 10 seconds; globs read each
// projects directory once per pattern, and stat every transcript to learn it is not a directory. One walk reads each
// directory once and takes that from the directory entry (walkProjects).
func (n *Node) projectTranscripts() []string {
	var mains, subs, flows []string
	seen := map[string]bool{}
	for _, p := range n.projectDirs() {
		if n.sessionScope != nil && !sessionScopeWithin(n.sessionScope.claude, p) {
			continue
		}
		var m, s, f []string
		if hasGlobMeta(p) { // the globs would read p as a pattern: let them
			m, _ = filepath.Glob(filepath.Join(p, "*", "*.jsonl"))
			s, _ = filepath.Glob(filepath.Join(p, "*", "*", "subagents", "*.jsonl"))
			f, _ = filepath.Glob(filepath.Join(p, "*", "*", "subagents", "workflows", "*", "agent-*.jsonl"))
		} else {
			key := inventory.Physical(p)
			if seen[key] {
				continue
			}
			seen[key] = true
			m, s, f = n.projectInventory.Projects(filepath.Clean(p), time.Now())
		}
		for _, path := range m {
			if n.scopedTranscript(path) {
				mains = append(mains, path)
			}
		}
		for _, path := range s {
			if n.scopedTranscript(path) {
				subs = append(subs, path)
			}
		}
		for _, path := range f {
			if n.scopedTranscript(path) {
				flows = append(flows, path)
			}
		}
	}
	return append(append(mains, subs...), flows...)
}

// hasGlobMeta reports whether path holds a character filepath.Glob treats as a pattern (its hasMeta).
func hasGlobMeta(path string) bool {
	meta := `*?[\`
	if runtime.GOOS == "windows" {
		meta = `*?[`
	}
	return strings.ContainsAny(path, meta)
}
