package node

import (
	"context"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// codexAppDBGlob is what codexAppDBPath and codexHistoryDBPath glob with (tests count the globs).
var codexAppDBGlob = filepath.Glob

// codexAppDBPath is the newest state database in home (state_5.sqlite in 2026-11): its number goes up with its schema.
func codexAppDBPath(home string) string {
	paths, _ := codexAppDBGlob(filepath.Join(home, "state_*.sqlite"))
	return codex.NewestStateDB(paths)
}

func (n *Node) applyCodexGoals(ctx context.Context, list []proto.Session, now time.Time, query func(context.Context, string) (map[string]proto.GoalInfo, error)) {
	if n.codices == nil {
		return
	}
	byHome := map[string]codex.GoalSnapshot{}
	for i := range list {
		s := &list[i]
		if s.Agent != "codex" {
			continue
		}
		src, known := n.codexSource(s.SessionID)
		if !known {
			if s.SourceKind != "" || !validID(s.SessionID) {
				continue
			}
			src = codexSource{home: n.codexPaneHome(s.PaneID), thread: s.SessionID}
		}
		db, read := byHome[src.home]
		if !read {
			db = n.codices.goals.Read(ctx, src.home, now, query)
			byHome[src.home] = db
		}
		s.Goal = db.Goal(src.thread, s.Goal)
	}
}

// codexAppThreadOf: src is a chat the Codex App's sidebar lists that has no rollout, and its row in the App's database.
func codexAppThreadOf(src codexSource) (codex.AppThread, bool) {
	if src.path != "" {
		return codex.AppThread{}, false
	}
	t, ok := desktopCatalog.Threads(src.home)[src.thread]
	return t, ok
}

// registerCodexAppThreads registers the chats the Codex App's sidebar lists, which rollouts misses when their rollout is
// older than its two weeks or gone: with the rollout the App's database names while it exists, else with none.
func (n *Node) registerCodexAppThreads(home string, pass *listPass) {
	if n.codexHomeBlocked(home) { // blocked since the caller listed its homes: its databases are not read
		return
	}
	threads := desktopCatalog.Threads(home)
	if len(threads) == 0 {
		return
	}
	canonical := codex.CanonicalHome(home, n.home)
	for _, t := range threads {
		path := ""
		if t.RolloutPath != "" {
			if _, err := pass.stat(t.RolloutPath); err == nil {
				path = t.RolloutPath
				if !pathWithin(path, canonical) {
					// The App names the rollout as it reached its home, which may be through a link (macOS's /var, a
					// linked ~/.codex). The rollout scan registers the same file under the resolved home, so register
					// it resolved too, or the two spellings of one file contend for the chat's path.
					path = realPath(path)
				}
			}
		}
		n.registerCanonicalCodex(canonical, t.ID, path)
	}
}
