package managerstore

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SessionView binds the read position to the same receipt as the foreground watermark.
type SessionView struct {
	SeenAt  time.Time
	Seq     int64
	History string
}

type SessionCompletion struct {
	CompletedAt time.Time
	SessionView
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
	rows, err := d.Query(ctx, `SELECT machine_id, session_id, completed_at, seen_at, last_read_seq, last_read_history
		FROM session_views WHERE completed_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]SessionCompletion{}
	for rows.Next() {
		var m, s string
		var v SessionCompletion
		if err := rows.Scan(&m, &s, &v.CompletedAt, &v.SeenAt, &v.Seq, &v.History); err != nil {
			return nil, err
		}
		out[[2]string{m, s}] = v
	}
	return out, rows.Err()
}

// ---- session views ----

// MarkSeen replaces the whole receipt only when newer, including after out-of-order writes.
func (d *Store) MarkSeen(ctx context.Context, machine, session string, view SessionView) error {
	_, err := d.Exec(ctx, `INSERT INTO session_views (machine_id, session_id, seen_at, last_read_seq, last_read_history)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (machine_id, session_id) DO UPDATE SET seen_at = excluded.seen_at,
			last_read_seq = excluded.last_read_seq, last_read_history = excluded.last_read_history
		WHERE excluded.seen_at > session_views.seen_at`, machine, session, view.SeenAt, view.Seq, view.History)
	return err
}

// seenTimesSQL reads the recent views through session_views_seen; the table keeps every session ever viewed.
const seenTimesSQL = `SELECT machine_id, session_id, seen_at, last_read_seq, last_read_history FROM session_views WHERE seen_at > (SELECT persona_shift(persona_now(), -2.592e+06))`

// SeenTimes returns when each session was last looked at (last 30 days).
func (d *Store) SeenTimes(ctx context.Context) (map[[2]string]SessionView, error) {
	rows, err := d.Query(ctx, seenTimesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]SessionView{}
	for rows.Next() {
		var m, s string
		var v SessionView
		if err := rows.Scan(&m, &s, &v.SeenAt, &v.Seq, &v.History); err != nil {
			return nil, err
		}
		out[[2]string{m, s}] = v
	}
	return out, rows.Err()
}
