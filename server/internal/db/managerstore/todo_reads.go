package managerstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// todoReadsKept is how long a read mark outlives its last read: a conversation away that long reads notes again.
const todoReadsKept = 30 * 24 * time.Hour

// TodoRead is what one conversation or Agent last received of a to-do's notes through todo_get: the specification
// revision, the hash of the notes it saw, and whether its context was compacted since.
type TodoRead struct {
	SpecRev   int
	NotesHash string
	Compacted bool
	ReadAt    time.Time
}

// TodoRead is session's read mark on to-do todoID; ok is false when it has none.
func (d *Store) TodoRead(ctx context.Context, session, todoID string) (r TodoRead, ok bool, err error) {
	var compacted int
	err = d.QueryRow(ctx, `SELECT spec_rev, notes_hash, compacted, read_at FROM todo_reads WHERE session = $1 AND todo_id = $2`,
		session, todoID).Scan(&r.SpecRev, &r.NotesHash, &compacted, &r.ReadAt)
	if errors.Is(err, db.ErrNoRows) {
		return TodoRead{}, false, nil
	}
	r.Compacted = compacted != 0
	return r, err == nil, err
}

// PutTodoRead stores session's read mark on to-do todoID and drops marks not read for todoReadsKept.
func (d *Store) PutTodoRead(ctx context.Context, session, todoID string, r TodoRead) error {
	compacted := 0
	if r.Compacted {
		compacted = 1
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO todo_reads (session, todo_id, spec_rev, notes_hash, compacted, read_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (session, todo_id) DO UPDATE SET spec_rev = excluded.spec_rev, notes_hash = excluded.notes_hash,
				compacted = excluded.compacted, read_at = excluded.read_at`,
			session, todoID, r.SpecRev, r.NotesHash, compacted, r.ReadAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM todo_reads WHERE read_at < $1`, r.ReadAt.Add(-todoReadsKept))
		return err
	})
}

// CompactTodoReads marks every read of session as made before its context was compacted.
func (d *Store) CompactTodoReads(ctx context.Context, session string) error {
	_, err := d.Exec(ctx, `UPDATE todo_reads SET compacted = 1 WHERE session = $1`, session)
	return err
}
