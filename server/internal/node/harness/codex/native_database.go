package codex

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/sqlitecli"
)

// NativeDBRefresh amortizes native database reads across rows in a list pass.
const NativeDBRefresh = 5 * time.Second

func ReadNativeThreads(ctx context.Context, db, where string) (map[string]AppThread, error) {
	sqlite, err := sqlitecli.Program()
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	q := func(settings string) string {
		// Native threads can store the whole opening prompt in title. Project unnamed titles before caching or sending them.
		return `SELECT id, rollout_path AS rolloutPath, COALESCE(NULLIF(name, ''), substr(title, 1, 256)) AS title, cwd, source, ` +
			// A native CLI may put a prefix of its opening prompt in name, even when the title
			// contains the complete request. Only recover that clipped opening tag. Keep user-chosen names.
			`CASE WHEN instr(name, '<persona-context kind="') = 1 AND instr(name, '>') = 0 ` +
			`AND name = substr(title, 1, length(name)) AND length(name) < length(title) THEN substr(title, 1, 8192) END AS contextPrompt, ` +
			`COALESCE(updated_at_ms, updated_at * 1000) AS updatedAtMs` + settings + ` FROM threads WHERE ` + where
	}
	target := sqlitecli.Target(db)
	query := func(settings string) ([]byte, error) {
		return sqlitecli.JSONFrom(cctx, sqlite, target, q(settings))
	}
	const settings = `, COALESCE(model, '') AS model, COALESCE(reasoning_effort, '') AS effort`
	out, err := query(settings + `, COALESCE(model_provider, '') AS modelProvider`)
	if err != nil {
		out, err = query(settings)
	}
	if err != nil { // a schema without those columns: the rest as before
		out, err = query("")
	}
	if err != nil {
		return nil, err
	}
	return DecodeThreads(out, harness.PromptTitle)
}
