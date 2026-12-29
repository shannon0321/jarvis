package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// ErrThreadTaken: the thread is already bound to another todo (a thread belongs to at most one).
var ErrThreadTaken = errors.New("that thread is already bound to another todo")

// TodoThread is the chat thread a todo is bound to (#5279): the channel it lives on, the chat and the thread in it,
// and a title to show. The first three name the thread; none of them is empty in a stored binding.
type TodoThread struct {
	Channel  string `json:"channel"`
	ChatID   string `json:"chat_id"`
	ThreadID string `json:"thread_id"`
	Title    string `json:"title"`
}

// ListTodoThreads returns the bindings of all todos that have one, by todo id.
func (d *Store) ListTodoThreads(ctx context.Context) (map[string]TodoThread, error) {
	rows, err := d.Query(ctx, `SELECT id, thread FROM todos WHERE thread IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TodoThread{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var th TodoThread
		if err := json.Unmarshal(raw, &th); err != nil {
			return nil, err
		}
		out[id] = th
	}
	return out, rows.Err()
}

// SetTodoThread binds todo todoID to th (replacing the thread it had) and moves its updated_at to at. ErrTodoNotFound
// when the todo is gone, ErrThreadTaken when another todo holds the thread.
func (d *Store) SetTodoThread(ctx context.Context, todoID string, th TodoThread, at time.Time) error {
	raw, err := json.Marshal(th)
	if err != nil {
		return err
	}
	tag, err := d.Exec(ctx, `UPDATE todos SET thread = $2, updated_at = $3 WHERE id = $1`, todoID, json.RawMessage(raw), at)
	if db.IsUniqueViolation(err) {
		return ErrThreadTaken
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTodoNotFound
	}
	return nil
}

// ClearTodoThread unbinds todo todoID and moves its updated_at to at; changed is false (and updated_at stays) when it
// had no thread. ErrTodoNotFound when the todo is gone.
func (d *Store) ClearTodoThread(ctx context.Context, todoID string, at time.Time) (changed bool, err error) {
	tag, err := d.Exec(ctx, `UPDATE todos SET thread = NULL, updated_at = $2 WHERE id = $1 AND thread IS NOT NULL`, todoID, at)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() > 0 {
		return true, nil
	}
	var exists bool
	if err := d.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM todos WHERE id = $1)`, todoID).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrTodoNotFound
	}
	return false, nil
}
