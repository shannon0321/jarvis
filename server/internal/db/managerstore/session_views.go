package managerstore

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type SessionCompletion struct {
	CompletedAt time.Time
	SeenAt      time.Time
}

const advanceCompletion = `INSERT INTO session_views (machine_id, session_id, seen_at, completed_at)
		VALUES ($1, $2, $4, $3)
		ON CONFLICT (machine_id, session_id) DO UPDATE SET completed_at = max(coalesce(session_views.completed_at, $3), $3)`

// RecordSessionCompletion advances the foreground watermark without advancing the owner's read cursor.
func (d *Store) RecordSessionCompletion(ctx context.Context, machine, session string, at time.Time) error {
	_, err := d.Exec(ctx, advanceCompletion,
		machine, session, at, time.Unix(0, 0).UTC())
	return err
}

// CommitTerminalTurn records each occurrence and its completion together.
// A native history can restart at cursor one after the local inventory ages
// out. Only the active epoch and native identity decide whether it is new.
func (d *Store) CommitTerminalTurn(ctx context.Context, machine, session string, epoch int64, end proto.TerminalTurn) (bool, error) {
	var pending bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		result, err := tx.Exec(ctx, `INSERT INTO session_turn_receipts(machine_id,session_id,epoch,native_id,cursor)
    SELECT $1,$2,$3,$4,$5
    WHERE $3=coalesce((SELECT CASE WHEN deleted_at IS NULL THEN epoch ELSE 0 END
        FROM logical_conversations WHERE machine_id=$1 AND session_id=$2),1)
    ON CONFLICT(machine_id,session_id,epoch,native_id) DO UPDATE SET cursor=excluded.cursor
    WHERE session_turn_receipts.published=0`, machine, session, epoch, end.NativeID, end.Cursor)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		pending = true
		_, err = tx.Exec(ctx, advanceCompletion, machine, session, end.At.UTC().Truncate(time.Microsecond), time.Unix(0, 0).UTC())
		return err
	})
	return pending, err
}

func (d *Store) MarkTerminalPublished(ctx context.Context, machine, session string, epoch int64, native string) error {
	_, err := d.Exec(ctx, `UPDATE session_turn_receipts SET published=1
    WHERE machine_id=$1 AND session_id=$2 AND epoch=$3 AND native_id=$4`, machine, session, epoch, native)
	return err
}

// SessionCompletions includes the corresponding cursor even if it predates the recent-views window.
func (d *Store) SessionCompletions(ctx context.Context) (map[[2]string]SessionCompletion, error) {
	rows, err := d.Query(ctx, `SELECT machine_id, session_id, completed_at, seen_at
		FROM session_views WHERE completed_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]SessionCompletion{}
	for rows.Next() {
		var m, s string
		var v SessionCompletion
		if err := rows.Scan(&m, &s, &v.CompletedAt, &v.SeenAt); err != nil {
			return nil, err
		}
		out[[2]string{m, s}] = v
	}
	return out, rows.Err()
}

// ---- session views ----

// MarkSeen records that the user looked at a session now.
func (d *Store) MarkSeen(ctx context.Context, machine, session string, at time.Time) error {
	_, err := d.Exec(ctx, `INSERT INTO session_views (machine_id, session_id, seen_at) VALUES ($1, $2, $3)
		ON CONFLICT (machine_id, session_id) DO UPDATE SET seen_at = max(coalesce(session_views.seen_at, $3), $3)`, machine, session, at)
	return err
}

// seenTimesSQL reads the recent views through session_views_seen; the table keeps every session ever viewed.
const seenTimesSQL = `SELECT machine_id, session_id, seen_at FROM session_views WHERE seen_at > persona_shift(persona_now(), -2.592e+06)`

// SeenTimes returns when each session was last looked at (last 30 days).
func (d *Store) SeenTimes(ctx context.Context) (map[[2]string]time.Time, error) {
	rows, err := d.Query(ctx, seenTimesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]time.Time{}
	for rows.Next() {
		var m, s string
		var t time.Time
		if err := rows.Scan(&m, &s, &t); err != nil {
			return nil, err
		}
		out[[2]string{m, s}] = t
	}
	return out, rows.Err()
}
