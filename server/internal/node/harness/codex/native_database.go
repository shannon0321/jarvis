package codex

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/sqlitecli"
	"github.com/shannon0321/jarvis/server/internal/transcript"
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
		heading := "'" + transcript.QuotedReferenceHeading + "'"
		lead := "'" + transcript.QuotedReferenceLead + "'"
		// Load the full prompt for reference previews before taking the usual 256-character title.
		return `SELECT id, rollout_path AS rolloutPath, COALESCE(name, '') AS name, COALESCE(NULLIF(name, ''), substr(title, 1, 256)) AS title, cwd, source, ` +
			`CASE WHEN (COALESCE(name, '') = '' OR instr(name, ` + lead + `) > 0) AND instr(title, ` + heading + `) > 0 THEN title END AS quotedOpening, ` +
			// Legacy clipped context tags also carry the opening for title derivation.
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
	return DecodeThreads(out)
}
