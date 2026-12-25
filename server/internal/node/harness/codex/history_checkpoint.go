package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type historyCheckpoint struct {
	file                 os.FileInfo
	rollout, cwd, source string
	cursor               time.Time
	next, through, rows  int64
	stable               bool
	legacy               bool
}

// ReadHistoryUpdate uses the native Codex projection's transaction cursor.
// Closed turn fields are immutable and every item insert or replacement carries
// its update ordinal, including late results for already closed turns.
// The upstream contract is in thread-store/src/local/thread_history.rs.
func ReadHistoryUpdate(ctx context.Context, db string, thread AppThread, previous any, query HistoryQuery) (transcript.IndexedUpdate, error) {
	full := func(checkpoint any) (transcript.IndexedUpdate, error) {
		records, err := ReadHistory(ctx, db, thread, query)
		return transcript.IndexedUpdate{Records: records, Checkpoint: checkpoint}, err
	}
	// A continuation has independently committed source segments.
	if !thread.Paginated || !nodeclient.ValidSessionID(thread.ID) {
		return full(nil)
	}
	segments, err := codexHistorySegments(filepath.Dir(db), thread)
	if err != nil || len(segments) != 1 || segments[0].id != thread.ID || segments[0].end != nil {
		return full(nil)
	}
	st, err := os.Stat(db)
	if err != nil {
		return full(nil)
	}
	prev, _ := previous.(historyCheckpoint)
	sameDB := prev.file != nil && os.SameFile(st, prev.file)
	if sameDB && prev.legacy {
		return full(prev)
	}
	proof := "0"
	if prev.stable && prev.rows > 0 && sameDB &&
		prev.rollout == thread.RolloutPath && prev.cwd == thread.Cwd && prev.source == thread.Source {
		proof = fmt.Sprintf(`
next_ordinal > %[1]d AND
(SELECT count(*) FROM thread_turns t LEFT JOIN thread_items i USING (thread_id, turn_id)
 WHERE t.thread_id = '%[2]s' AND t.rollout_ordinal <= %[3]d) = %[4]d AND
NOT EXISTS (
 SELECT 1 FROM thread_items i JOIN thread_turns t USING (thread_id, turn_id)
 WHERE i.thread_id = '%[2]s' AND i.updated_at_ordinal >= %[1]d AND t.rollout_ordinal <= %[3]d
) AND NOT EXISTS (
 SELECT 1 FROM thread_turns t WHERE t.thread_id = '%[2]s' AND t.rollout_ordinal <= %[3]d
 AND (t.status NOT IN ('completed', 'failed', 'interrupted')
      OR t.rollout_end_ordinal IS NULL OR t.rollout_end_ordinal >= %[1]d)
)`, prev.next, thread.ID, prev.through, prev.rows)
	}

	// Verify the boundary and read its rows in one SQLite read transaction.
	// The control row also describes an append whose active turn is hidden.
	const selectRows = `
WITH revision AS (
 SELECT coalesce(max(next_rollout_ordinal), -1) AS next_ordinal
 FROM thread_history_projection_state WHERE thread_id = '%[1]s'
), boundary AS MATERIALIZED (
 SELECT next_ordinal, CASE WHEN %[2]s THEN %[3]d ELSE -1 END AS after_turn FROM revision
)
SELECT -1 AS history_ordinal, '' AS turn_id, '' AS status, -1 AS duration_ms,
       '' AS error_json, 0 AS created_at_ms, '' AS item_json, NULL AS terminal_ordinal,
       next_ordinal, after_turn, 0 AS item_ordinal, NULL AS item_update_ordinal
FROM boundary
UNION ALL
SELECT t.rollout_ordinal, t.turn_id, t.status, coalesce(t.duration_ms, -1), coalesce(t.error_json, ''),
       coalesce(i.created_at_ms, 0), coalesce(i.item_json, ''), t.rollout_end_ordinal,
       b.next_ordinal, b.after_turn, i.rollout_ordinal, i.updated_at_ordinal
FROM boundary b
CROSS JOIN thread_turns t
LEFT JOIN thread_items i ON i.thread_id = t.thread_id AND i.turn_id = t.turn_id
WHERE t.thread_id = '%[1]s' AND t.rollout_ordinal > b.after_turn
ORDER BY history_ordinal, item_ordinal
`
	var result []indexedRow
	if err := query(ctx, db, fmt.Sprintf(selectRows, thread.ID, proof, prev.through), &result); err != nil || len(result) == 0 {
		// Cache the schema fallback for this database instance so its hot reads
		// do not start a second SQLite process just to reject the new query.
		return full(historyCheckpoint{file: st, legacy: true})
	}
	if current, err := os.Stat(db); err != nil || !os.SameFile(st, current) {
		return full(nil)
	}
	// One rollout event can project multiple turns. Its ordinal then cannot
	// identify a boundary, so use the lineage reader's distinct turn ranks.
	for i := 2; i < len(result); i++ {
		if result[i].Ordinal == result[i-1].Ordinal && result[i].TurnID != result[i-1].TurnID {
			return full(historyCheckpoint{file: st, legacy: true})
		}
	}
	head := result[0]
	appendOnly := head.After >= 0
	next := historyCheckpoint{
		file: st, rollout: thread.RolloutPath, cwd: thread.Cwd, source: thread.Source,
		next: head.Next, stable: head.Next >= 0,
	}
	if appendOnly {
		next.through, next.rows, next.cursor = prev.through, prev.rows, prev.cursor
	}
	records, next := projectHistoryRows(thread, result[1:], next)
	return transcript.IndexedUpdate{Records: records, Append: appendOnly, Checkpoint: next}, nil
}
