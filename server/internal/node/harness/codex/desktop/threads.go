package desktop

import (
	"context"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// codexAppThreads: the database's unarchived rows of the chats the Codex App's sidebar lists, by thread id; nil without
// the App's state or its database. The list is rebuilt every second and asks for each row: within NativeDBRefresh the
// last answer is given without touching a file. A read that fails keeps the last rows read.
func (d *Catalog) Threads(home string) map[string]codex.AppThread {
	return d.threads.Get(home, func() (string, func() (map[string]codex.AppThread, error)) {
		app := d.State(home)
		db := ""
		if app != nil { // the migrated App's sidebar is the database alone: read it even with no legacy ids (#6388)
			db = d.database(home)
		}
		if db == "" {
			return "", nil
		}
		ids := app.ThreadIDs()
		return filemeta.Stamp(db) + filemeta.Stamp(db+"-wal") + strings.Join(ids, ","), func() (map[string]codex.AppThread, error) {
			return ReadThreads(context.Background(), db, ids)
		}
	})
}

// ReadThreads reads the unarchived rows of ids (validID only: they are put in the query as they are), plus
// the migrated App's sidebar chats and their subagents, which have no legacy sidebar key (#6388). Exec runs are not
// sidebar chats; subagent rows must stay available so their origin and guardian filters still work once the rollout
// is gone (#8191). That second read is a separate query so a schema without the originator column keeps the explicit
// sidebar answer instead of failing it.
func ReadThreads(ctx context.Context, db string, ids []string) (map[string]codex.AppThread, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !nodeclient.ValidSessionID(id) })
	byID := map[string]codex.AppThread{}
	if len(ids) > 0 {
		rows, err := codex.ReadNativeThreads(ctx, db, `archived = 0 AND id IN ('`+strings.Join(ids, "', '")+`')`)
		if err != nil {
			return nil, err
		}
		byID = rows
	}
	migrated, err := codex.ReadNativeThreads(ctx, db, `archived = 0 AND source != '' AND source != 'exec' AND originator IN ('Codex Desktop', 'codex_work_desktop')`)
	if err == nil {
		for id, t := range migrated {
			// Subagent metadata is needed for parent folding and guardian suppression. Other inferred sources are not
			// desktop conversations; explicit sidebar IDs above remain authoritative for legacy rows.
			if strings.TrimSpace(t.Source) != "vscode" && !t.Origin().Subagent {
				continue
			}
			if _, ok := byID[id]; !ok {
				byID[id] = t
			}
		}
	}
	return byID, nil
}
