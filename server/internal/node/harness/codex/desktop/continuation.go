package desktop

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// Continuation is the native source available for resuming a released chat.
// The host validates the source identity, working directory and writer lease.
type Continuation struct {
	Cwd     string
	Rollout string
}

// MigratedContinuation checks both native origins when a Desktop chat has a
// rollout and an indexed row but no legacy sidebar entry.
func (d *Catalog) MigratedContinuation(home, thread string, origin codex.Origin) bool {
	if !origin.Desktop || origin.Exec || origin.Subagent || origin.Parent != "" {
		return false
	}
	row, indexed := d.Threads(home)[thread]
	return indexed && strings.TrimSpace(row.Source) == "vscode"
}

// ReadContinuation reads the current native record. A state database takes
// precedence over the rollout even when the record is missing or unreadable.
func (d *Catalog) ReadContinuation(ctx context.Context, home, thread, rollout string, historyDB func(string) string, readOrigin func(string) codex.Origin) (Continuation, bool) {
	if !nodeclient.ValidSessionID(thread) {
		return Continuation{}, false
	}
	if db := d.database(home); db != "" {
		where := "archived = 0 AND id = '" + thread + "'"
		if rollout == "" {
			if historyDB(home) == "" {
				return Continuation{}, false
			}
			where += " AND history_mode = 'paginated'"
		}
		rows, err := codex.ReadNativeThreads(ctx, db, where)
		row, found := rows[thread]
		if err != nil || !found {
			return Continuation{}, false
		}
		if origin := row.Origin(); origin.Exec || origin.Subagent {
			return Continuation{}, false
		}
		return Continuation{Cwd: row.Cwd}, true
	}
	if rollout == "" {
		return Continuation{}, false
	}
	if origin := readOrigin(rollout); origin.Exec || origin.Subagent {
		return Continuation{}, false
	}
	return Continuation{Rollout: rollout}, true
}
