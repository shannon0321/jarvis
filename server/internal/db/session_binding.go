package db

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

var ErrBindingChanged = errors.New("session binding changed")

// HasPreparedSupervisor exposes only catalog eligibility. Tool execution requires
// the current supervisor recorded on the to-do.
func (d *DB) HasPreparedSupervisor(ctx context.Context, machine, session string) (bool, error) {
	var granted bool
	err := d.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM supervision_session_bindings b JOIN todos t ON t.id = b.todo_id
		LEFT JOIN todo_supervision s ON s.todo_id = b.todo_id
		WHERE b.launch_id = $1 AND t.done_at IS NULL AND b.binding ->> 'logical_id' = $1
		AND b.binding ->> 'machine' = $2 AND b.binding ->> 'role' = 'leader' AND b.binding ->> 'state' = $3
		AND (b.binding ->> 'epoch') = COALESCE(s.revision, 0)
	)`, session, machine, assistantwire.SessionPrepared).Scan(&granted)
	return granted, err
}

// PrepareTaskSession durably records the role, model and business intent
// before any native command. Reusing the same launch ID never starts another
// binding with modified options.
func (d *DB) PrepareTaskSession(ctx context.Context, binding assistantwire.SessionBinding) error {
	if binding.State != assistantwire.SessionPrepared || binding.LaunchID == "" || binding.LogicalID == "" ||
		binding.Intent.ID == "" || binding.Intent.Text == "" && len(binding.Intent.Images) == 0 {
		return errors.New("incomplete session binding")
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	return d.Transaction(ctx, func(tx *Tx) error {
		var open bool
		if err := tx.QueryRow(ctx, `SELECT done_at IS NULL FROM todos WHERE id = $1`, binding.TodoID).Scan(&open); err != nil {
			return err
		}
		if !open {
			return ErrTodoCompleted
		}
		var epoch int
		err := tx.QueryRow(ctx, `SELECT revision FROM todo_supervision WHERE todo_id = $1`, binding.TodoID).Scan(&epoch)
		if err != nil && !errors.Is(err, ErrNoRows) {
			return err
		}
		if epoch != binding.Epoch {
			return ErrBindingChanged
		}
		tag, err := tx.Exec(ctx, `INSERT INTO supervision_session_bindings (launch_id, todo_id, binding)
			VALUES ($1,$2,$3) ON CONFLICT (launch_id) DO UPDATE SET binding = EXCLUDED.binding
			WHERE persona_json_equal(supervision_session_bindings.binding, EXCLUDED.binding)`, binding.LaunchID, binding.TodoID, string(raw))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrBindingChanged
		}
		return nil
	})
}

// UpdateTaskSession records readiness, confirmation or cancellation with a
// compare-and-set against the caller's launch, epoch and previous state.
func (d *DB) UpdateTaskSession(ctx context.Context, binding assistantwire.SessionBinding, previous string) error {
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	tag, err := d.pool.Exec(ctx, `UPDATE supervision_session_bindings SET binding = $4
		WHERE launch_id = $1 AND (binding ->> 'epoch') = $2 AND binding ->> 'state' = $3
		AND (json($4) ->> 'state' = 'closed' OR EXISTS (
			SELECT 1 FROM todos t LEFT JOIN todo_supervision s ON s.todo_id = t.id
			WHERE t.id = supervision_session_bindings.todo_id AND t.done_at IS NULL AND COALESCE(s.revision, 0) = $2
		))`,
		binding.LaunchID, binding.Epoch, previous, string(raw))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrBindingChanged
	}
	return nil
}

func (d *DB) PendingTaskSessions(ctx context.Context, limit int) ([]assistantwire.SessionBinding, error) {
	rows, err := d.pool.Query(ctx, `SELECT binding FROM supervision_session_bindings
		WHERE binding ->> 'state' IN ('prepared', 'ready')
		ORDER BY (binding ->> 'state' = 'ready') DESC, binding ->> 'prepared_at' DESC, launch_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, func(row CollectableRow) (binding assistantwire.SessionBinding, err error) {
		var saved struct {
			assistantwire.SessionBinding
			Intent struct {
				assistantwire.FirstIntent
				Attachments string `json:"attachments"`
			} `json:"intent"`
		}
		var raw []byte
		if err = row.Scan(&raw); err != nil {
			return binding, err
		}
		if err = json.Unmarshal(raw, &saved); err != nil {
			return binding, err
		}
		binding = saved.SessionBinding
		binding.Intent = saved.Intent.FirstIntent
		// Older pending launches stored this user content apart from the prompt.
		if saved.Intent.Attachments != "" {
			binding.Intent.Text += "\n\n" + saved.Intent.Attachments
		}
		return binding, nil
	})
}
