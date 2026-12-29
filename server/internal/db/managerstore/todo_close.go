package managerstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// DoneBySuperseded marks a to-do closed because another took its work over (task_plan's supersedes): the successor's
// brief link names it in task_brief_todos.continues.
const DoneBySuperseded = "superseded"

// ErrSupersedeRefused: the to-do to replace is closed or a concern, or its successor has no brief link that could carry
// the link (or one that continues another to-do already). Nothing was written.
var ErrSupersedeRefused = errors.New("the to-do cannot be superseded: it is closed or a concern, or its successor carries no brief link to it")

// Close is one way a to-do ends. All it changes is one transaction: the row, the ledger, which keeps the verdict and
// loses every position, check and hold, the to-dos that wait for a superseded one, and the open decisions nobody could
// act on any more.
type Close struct {
	By     string // done_by: "" the owner, else one of DoneByAuto, Review, Cancelled, Superseded and Reported
	Reason string
	// WorkSince is when the work that was judged finished began: a to-do reopened since stays open.
	WorkSince *time.Time
	// Ledger is the to-do's ledger as the close leaves it; nil when it has none.
	Ledger *TodoSupervisionRow
	// Successor took the work of a superseded to-do over: its brief continues it, and the to-do's Agents are let go.
	Successor string
	// After are the prerequisites, from now on, of the to-dos that waited for a superseded one.
	After map[string][]string
	// Withdraw ends an open decision of the to-do, and reports whether it did.
	Withdraw func(r *ExternalDecision, at time.Time) bool
}

// Apply closes cur at at. It reports false, and changes nothing, when cur is closed already, a failed start the hub would
// close by itself, a concern without its report, or reopened since the work was judged.
func (c Close) Apply(cur *TodoRow, at time.Time) bool {
	switch {
	case cur.DoneAt != nil, cur.StartError != "" && c.By == DoneByAuto,
		cur.Kind == KindConcern && c.By != DoneByReported,
		c.WorkSince != nil && cur.ReopenedAt != nil && !cur.ReopenedAt.Before(*c.WorkSince):
		return false
	}
	cur.DoneAt, cur.DoneBy, cur.DoneReason, cur.UpdatedAt = &at, c.By, c.Reason, at
	cur.StartError, cur.StartFailedAt = "", nil
	return true
}

// CloseTodo closes to-do id by c at at, and returns its row. closed is false, and nothing is written, when it does not
// close (Apply). ErrTodoNotFound when it is gone; ErrSupersedeRefused when its successor cannot continue it.
func (d *Store) CloseTodo(ctx context.Context, id string, c Close, at time.Time) (row *TodoRow, closed bool, err error) {
	at = at.UTC()
	var cur TodoRow
	err = d.Transaction(ctx, func(tx *db.Tx) error {
		cur = TodoRow{}
		if err := tx.QueryRow(ctx, `SELECT `+todoColumns+` FROM todos WHERE id = $1`, id).Scan(todoDest(&cur)...); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return ErrTodoNotFound
			}
			return err
		}
		if closed = c.Apply(&cur, at); !closed {
			if c.Successor != "" {
				return ErrSupersedeRefused
			}
			return nil
		}
		return closeTodoTx(ctx, tx, cur, c, at)
	})
	if err != nil {
		return nil, false, err
	}
	return &cur, closed, nil
}

// closeTodoTx writes row, which c closed at at, and everything else the close changes.
func closeTodoTx(ctx context.Context, tx *db.Tx, row TodoRow, c Close, at time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE todos SET done_at = $2, done_by = $3, done_reason = $4, start_error = $5, updated_at = $6,
		start_failed_at = $7 WHERE id = $1`, row.ID, row.DoneAt, row.DoneBy, row.DoneReason, row.StartError, row.UpdatedAt, row.StartFailedAt); err != nil {
		return err
	}
	return c.settle(ctx, tx, row.ID, at)
}

// settle writes what closing id changes beside its row.
func (c Close) settle(ctx context.Context, tx *db.Tx, id string, at time.Time) error {
	if c.Ledger != nil {
		if err := putTodoSupervision(ctx, tx, *c.Ledger); err != nil {
			return err
		}
	}
	if c.Successor != "" {
		if _, err := tx.Exec(ctx, `UPDATE todo_agents SET released_at = $2 WHERE todo_id = $1 AND released_at IS NULL`, id, at); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE task_brief_todos SET continues = $2 WHERE todo_id = $1 AND continues = '' AND todo_id <> $2`,
			c.Successor, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrSupersedeRefused
		}
	}
	for dependent, after := range c.After {
		if _, err := tx.Exec(ctx, `UPDATE todos SET after_ids = $2 WHERE id = $1`, dependent, nonNilIDs(after)); err != nil {
			return err
		}
	}
	if c.Withdraw == nil {
		return nil
	}
	return (&DecisionTx{ctx: ctx, tx: tx}).endOpen(id, at, c.Withdraw)
}

// endOpen updates each open decision of to-do id that end changes.
func (t *DecisionTx) endOpen(id string, at time.Time, end func(*ExternalDecision, time.Time) bool) error {
	rows, err := t.tx.Query(t.ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE todo_id = $1 AND state IN ('pending', 'snoozed')`, id)
	open, err := scanExternalDecisions(rows, err)
	if err != nil {
		return err
	}
	for _, r := range open {
		if end(&r, at) {
			if err := t.UpdateDecision(r); err != nil {
				return err
			}
		}
	}
	return nil
}
