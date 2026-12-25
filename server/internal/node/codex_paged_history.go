package node

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/filemeta"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/inventory"
	"github.com/shannon0321/jarvis/server/internal/stampcache"
)

// Paginated native threads keep their authoritative turns in the history database even while a rollout remains.
// A revert starts another rollout segment. Reading that segment alone loses the retained prefix.
var codexPagedDBs = stampcache.New[map[string]codex.AppThread](agyClock{}, codex.NativeDBRefresh)

// codexPaginatedThreads is home's paginated threads by id. Each list row asks: within
// codex.NativeDBRefresh the last answer is given without globbing home for its databases or stating them.
func codexPaginatedThreads(home string) map[string]codex.AppThread {
	home = inventory.Physical(home)
	return codexPagedDBs.Get(home, func() (string, func() (map[string]codex.AppThread, error)) {
		db := ""
		if codexHistoryDBPath(home) != "" {
			db = codexAppDBPath(home)
		}
		if db == "" {
			return "", nil
		}
		return filemeta.Stamp(db) + filemeta.Stamp(db+"-wal"), func() (map[string]codex.AppThread, error) {
			rows, err := codex.ReadNativeThreads(context.Background(), db, `archived = 0 AND history_mode = 'paginated'`)
			for id, row := range rows {
				row.Paginated = true
				rows[id] = row
			}
			return rows, err // a failed read keeps the last rows: older schemas keep their rollout and App-history paths
		}
	})
}

func codexPaginatedThreadOf(src codexSource) (codex.AppThread, bool) {
	t, ok := codexPaginatedThreads(src.home)[src.thread]
	return t, ok
}

func invalidateCodexPaginated(home string) {
	home = inventory.Physical(home)
	codexPagedDBs.Forget(home)
	codexRolloutIndex.Invalidate(home, true)
}
