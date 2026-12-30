package roomstore

import (
	"context"
	"encoding/json"
	"errors"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// TaskLog reads only inputs to the reducer. A numbered gap bounds through,
// even if unrelated chat has already arrived beyond it.
func (s Store) TaskLog(ctx context.Context, room, task string, through int64) ([]Line, error) {
	query := `SELECT ` + lineColumns + ` FROM room_lines WHERE room_id=$1 AND (seq<=$2 OR seq IS NULL AND kind='room_task') AND
        (kind='room_task' OR kind='said' AND json_extract(body,'$.room_task_id') IS NOT NULL
         OR kind='event' AND json_extract(body,'$.what')='left')`
	args := []any{room, through}
	if task != "" {
		query += ` AND (kind='event' OR json_extract(body,'$.room_task_id')=$3)`
		args = append(args, task)
	}
	return s.lines(ctx, query+" ORDER BY seq IS NULL,seq,rowid", args...)
}

// Depart keeps the host's membership change and its order in the same transaction.
func (s Store) Depart(ctx context.Context, side string, event Line) (bool, error) {
	var changed bool
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, `UPDATE room_people SET left_at=$3 WHERE room_id=$1 AND side_id=$2 AND left_at IS NULL AND EXISTS(SELECT 1 FROM rooms WHERE id=$1 AND closed_at IS NULL)`, event.Room, side, event.At)
		if err != nil || res.RowsAffected() == 0 {
			return err
		}
		if changed, err = insert(ctx, tx, event, true); err != nil {
			return err
		}
		if !changed {
			return errors.New("room departure id is taken")
		}
		return grow(ctx, tx, event.Room)
	})
	return changed, err
}

// StopExchange stores a private receipt on the originating public line.
func (s Store) StopExchange(ctx context.Context, room, root string, stop bool) error {
	_, err := s.change(ctx, room, `UPDATE room_lines SET exchange_stopped=$3
        WHERE room_id=$1 AND id=$2 AND seq IS NOT NULL AND exchange_stopped<>$3`, room, root, stop)
	return err
}

type Binding struct{ Todo, Step string }

// LocalSteps is the owner's private lookup. There is no peer lookup.
func (s Store) LocalSteps(ctx context.Context, room string) (map[string]string, error) {
	rows, err := s.db.Query(ctx, `SELECT step_id,todo_id FROM room_task_steps WHERE room_id=$1 AND version>=0`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var step, todo string
		if err := rows.Scan(&step, &todo); err != nil {
			return nil, err
		}
		out[step] = todo
	}
	return out, rows.Err()
}

var ErrExchangeStopped = errors.New("exchange stopped")

var ErrRoomClosed = errors.New("room closed")

var ErrBinding = errors.New("room task or binding changed")

// BindSteps reserves all opaque step keys before the first card projection.
// The revision fences the liveness check made by the planner.
func (s Store) BindSteps(ctx context.Context, room, task string, rev int64, bindings []Binding) error {
	return s.db.Transaction(ctx, func(tx *db.Tx) error {
		for _, b := range bindings {
			res, err := tx.Exec(ctx, `INSERT INTO room_task_steps(todo_id,room_id,room_task_id,step_id)
                SELECT $1,r.id,l.id,$4 FROM rooms r JOIN room_lines l ON l.room_id=r.id
                WHERE r.id=$2 AND l.id=$3 AND l.kind='room_task' AND r.closed_at IS NULL AND r.rev=$5
                  AND coalesce((SELECT json_extract(body,'$.state') FROM room_lines
                    WHERE room_id=$2 AND todo_id=$1 AND todo_id<>'' AND kind='task'
                    ORDER BY seq IS NULL DESC,seq DESC,rowid DESC LIMIT 1),'gone')='gone'
                ON CONFLICT(todo_id) DO UPDATE SET todo_id=excluded.todo_id
                WHERE room_id=excluded.room_id AND room_task_id=excluded.room_task_id AND version>=0`, b.Todo, room, task, b.Step, rev)
			if err != nil {
				return err
			}
			if res.RowsAffected() == 0 {
				return ErrBinding
			}
		}
		return nil
	})
}

// StepCheck validates the public snapshot against the same task history the
// writer sees. The caller owns the room rules and the outgoing text policy.
type StepCheck func(w.RoomTaskAction, []Line) error

func writeStep(ctx context.Context, tx *db.Tx, l Line, number bool, task string, step w.RoomTaskStep, card w.RoomTaskBody, check StepCheck) (Line, bool, error) {
	// A never-published worker has no public label to withdraw. Its private
	// tombstone prevents a late snapshot from creating a standalone card.
	if step.Version < 0 {
		return Line{}, false, nil
	}
	if card.State == cardGone && step.Version == 0 {
		_, err := tx.Exec(ctx, `UPDATE room_task_steps SET version=-1 WHERE todo_id=$1`, l.Todo)
		return Line{}, false, err
	}
	var title, state string
	if step.Version > 0 {
		err := tx.QueryRow(ctx, `SELECT json_extract(body,'$.step.public_title'),json_extract(body,'$.step.state')
            FROM room_lines WHERE room_id=$1 AND kind='room_task' AND json_extract(body,'$.room_task_id')=$2
            AND side_id=$3 AND json_extract(body,'$.step.step_id')=$4 AND json_extract(body,'$.step.version')=$5`,
			l.Room, task, l.Side, step.StepID, step.Version).Scan(&title, &state)
		if err != nil || card.Title == title && card.State == state {
			return Line{}, false, err
		}
	}
	step.Version++
	step.PublicTitle, step.State = card.Title, card.State
	if card.State == cardGone {
		step.PublicTitle, step.State = title, w.RoomStepWithdrawn
	}
	action := w.RoomTaskAction{Op: w.RoomTaskStepOp, RoomTaskID: task, Step: &step}
	rows, err := tx.Query(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id=$1 AND
        (kind='room_task' AND json_extract(body,'$.room_task_id')=$2 OR kind='event' AND json_extract(body,'$.what')='left'
         OR kind='said' AND json_extract(body,'$.room_task_id')=$2) ORDER BY seq IS NULL,seq,rowid`, l.Room, task)
	if err != nil {
		return Line{}, false, err
	}
	history, err := db.CollectRows(rows, scanLine)
	if err != nil {
		return Line{}, false, err
	}
	if err = check(action, history); err != nil {
		return Line{}, false, err
	}
	l.Call, l.Kind = "", w.RoomKindRoomTask
	l.Body, _ = json.Marshal(action)
	added, err := insert(ctx, tx, l, number)
	if err != nil || !added {
		return Line{}, false, err
	}
	if card.State == cardGone {
		_, err = tx.Exec(ctx, `DELETE FROM room_task_steps WHERE todo_id=$1`, l.Todo)
	} else {
		_, err = tx.Exec(ctx, `UPDATE room_task_steps SET version=$2 WHERE todo_id=$1`, l.Todo, step.Version)
	}
	if err != nil {
		return Line{}, false, err
	}
	if err = grow(ctx, tx, l.Room); err != nil {
		return Line{}, false, err
	}
	return lineByID(ctx, tx, l.ID)
}

// PendingSteps uses the unsent index. Only rooms with a queued snapshot
// need a projection to authorize publication.
func (s Store) PendingSteps(ctx context.Context, room string) (bool, error) {
	var found bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM room_lines WHERE room_id=$1 AND seq IS NULL
        AND kind='room_task' AND json_extract(body,'$.op')='step')`, room).Scan(&found)
	return found, err
}

// NumberSteps releases the host's local snapshots in enqueue order. A closed
// room or a newer control cannot be overtaken by a stale release.
func (s Store) NumberSteps(ctx context.Context, room string, rev int64, anchors []string) (bool, error) {
	ids, _ := json.Marshal(anchors)
	changed := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, `WITH queued AS MATERIALIZED (
            SELECT id, row_number() OVER (ORDER BY rowid) AS n FROM room_lines
            WHERE room_id=$1 AND seq IS NULL AND kind='room_task' AND json_extract(body,'$.op')='step'
                AND json_extract(body,'$.room_task_id') IN (SELECT value FROM json_each($3))
        ), head AS MATERIALIZED (SELECT coalesce(max(seq),0) AS last FROM room_lines WHERE room_id=$1)
        UPDATE room_lines SET seq=head.last+queued.n FROM queued,head
        WHERE room_lines.id=queued.id AND EXISTS (SELECT 1 FROM rooms WHERE id=$1 AND rev=$2 AND closed_at IS NULL)`, room, rev, string(ids))
		if err != nil || res.RowsAffected() == 0 {
			return err
		}
		changed = true
		return grow(ctx, tx, room)
	})
	return changed, err
}

// DropReservations undoes only unprojected assignments in a failed batch.
func (s Store) DropReservations(ctx context.Context, room, task string, todos []string) error {
	ids, _ := json.Marshal(todos)
	_, err := s.db.Exec(ctx, `DELETE FROM room_task_steps WHERE room_id=$1 AND room_task_id=$2
        AND version=0 AND todo_id IN (SELECT value FROM json_each($3))`, room, task, string(ids))
	return err
}

// PendingJoins returns locally bound, numbered candidates in host order.
// The planner checks the current holder and revision against the projection.
func (s Store) PendingJoins(ctx context.Context, room string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT l.id FROM room_lines l WHERE l.room_id=$1 AND l.seq IS NOT NULL
        AND l.id IN (SELECT room_task_id FROM room_task_steps WHERE room_id=$1 AND version>=0)
        ORDER BY l.seq`, room)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, db.RowTo[string])
}

// UnsettledProposals keeps the local origin separate from call collection.
func (s Store) UnsettledProposals(ctx context.Context, room, me string) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id=$1 AND side_id=$2
        AND kind='room_task' AND proposal_origin<>'' AND seq IS NOT NULL AND collected=0 ORDER BY seq`, room, me)
}

func (s Store) SettleProposal(ctx context.Context, room, line string) error {
	_, err := s.db.Exec(ctx, `UPDATE room_lines SET proposal_origin='' WHERE room_id=$1 AND id=$2 AND seq IS NOT NULL`, room, line)
	return err
}
