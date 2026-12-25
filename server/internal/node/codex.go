package node

import (
	"iter"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/inventory"
)

var codexRolloutIndex = codex.NewRolloutIndex(time.Now, inventory.Physical, codex.GlobRolloutPaths)

const codexWindow = codex.RolloutWindow

// codexRollout is the row used by the Node's shared host and usage adapters.
type codexRollout struct {
	id    string
	path  string
	mtime time.Time
	codex.RolloutMeta
}

func rollouts(home string) iter.Seq2[int, codexRollout] {
	return func(yield func(int, codexRollout) bool) {
		for i, row := range codexRolloutIndex.List(home) {
			if !yield(i, codexRollout{row.ID, row.Path, row.ModTime, row.RolloutMeta}) {
				return
			}
		}
	}
}

func rolloutSegments(home string) iter.Seq2[int, codexRollout] {
	return func(yield func(int, codexRollout) bool) {
		for i, row := range codexRolloutIndex.Segments(home) {
			if !yield(i, codexRollout{row.ID, row.Path, row.ModTime, row.RolloutMeta}) {
				return
			}
		}
	}
}

func rolloutPath(home, id string) string { return codexRolloutIndex.Path(home, id) }

func rolloutPathIn(home, id string, pass *listPass) string {
	if pass == nil {
		return rolloutPath(home, id)
	}
	return codexRolloutIndex.PathIn(home, id, &pass.rollouts)
}

func metaOf(home, path string) codex.RolloutMeta { return codexRolloutIndex.Meta(home, path) }

func mainThread(home, id string) string { return codexRolloutIndex.MainThread(home, id) }

func threadTitle(home, id string) string { return codexRolloutIndex.Title(home, id) }

func threadFormerlyNamed(home, id string, match func(string) bool) bool {
	return codexRolloutIndex.FormerlyNamed(home, id, match)
}

func codexTitleName(title string) (string, func(string) bool, bool) {
	return codex.ParsePaneTitle(title)
}

func (n *Node) codexHome() string {
	if n.sessionScope != nil {
		return n.sessionScope.codex
	}
	return filepath.Join(n.home, ".codex")
}

func (n *Node) codexPath(id string) string {
	if s, ok := n.codexSource(id); ok {
		return rolloutPath(s.home, s.thread)
	}
	return rolloutPath(n.codexHome(), id)
}
func (n *Node) codexTitle(id string) string {
	if s, ok := n.codexSource(id); ok {
		return threadTitle(s.home, s.thread)
	}
	return threadTitle(n.codexHome(), id)
}

// codexSession is the last fallback for other hosts: the newest unclaimed conversation in the pane's directory.
func (n *Node) codexSession(a host.Agent, taken map[string]host.Agent) string {
	if strings.LastIndex(a.Title, " | ") > 0 {
		return "" // a named thread could not be identified: never substitute another conversation from its directory
	}
	cwd := a.ForegroundCwd
	if cwd == "" {
		cwd = a.Cwd
	}
	home := n.codexPaneHome(a.PaneID)
	for _, r := range rollouts(home) {
		id := n.codexPublicID(home, r.id)
		if _, used := taken[id]; !used && !r.Subagent && r.Cwd != "" && (r.Cwd == cwd || r.Cwd == a.Cwd) {
			return id
		}
	}
	return ""
}

// codexByTitle finds the thread a Codex pane shows by the name in its title (codexTitleName). Of several threads with
// that name it keeps prefer (what the host or a start said). A herdr pane with an ambiguous title waits for stronger
// evidence. claimed prevents keeping a stale id when a uniquely matching thread is already taken.
func (n *Node) codexByTitle(a host.Agent, prefer string, taken map[string]host.Agent) (bestID string, claimed bool) {
	_, match, ok := codexTitleName(a.Title)
	if !ok {
		return "", false
	}
	home := n.codexPaneHome(a.PaneID)
	var best string
	var bestAt time.Time
	matches := 0
	for _, id := range codexRolloutIndex.Named(home, match) {
		p := rolloutPath(home, id)
		if p != "" && metaOf(home, p).Subagent {
			continue // a pane shows its conversation, never a subagent's thread
		}
		matches++
		public := n.codexPublicID(home, id)
		if _, used := taken[public]; used {
			claimed = true
			continue
		}
		if id == prefer || public == prefer {
			return id, claimed
		}
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && (best == "" || st.ModTime().After(bestAt)) {
			best, bestAt = id, st.ModTime()
		}
	}
	kind := host.ParsePane(a.PaneID).Kind
	if matches > 1 && kind == host.Herdr {
		return "", false // an ambiguous name neither identifies a thread nor contradicts a reported id
	}
	return best, claimed
}
