package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

var ErrBindingChanged = errors.New("session binding changed")

// HasPreparedSupervisor exposes only catalog eligibility. Tool execution requires
// the current supervisor recorded on the to-do.
func (d *Store) HasPreparedSupervisor(ctx context.Context, machine, session string) (bool, error) {
	var granted bool
	err := d.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM supervision_session_bindings b JOIN todos t ON t.id = b.todo_id
		LEFT JOIN todo_supervision s ON s.todo_id = b.todo_id
		WHERE b.launch_id = $1 AND (t.done_at IS NULL OR EXISTS (
			SELECT 1 FROM supervision_session_bindings seat WHERE seat.launch_id = 'seat:' || t.id
			AND seat.binding -> 'agent' ->> 'session_id' = b.launch_id
		)) AND b.binding ->> 'logical_id' = $1
		AND b.binding ->> 'machine' = $2 AND b.binding ->> 'role' = 'leader' AND b.binding ->> 'state' = $3
		AND (b.binding ->> 'epoch') = COALESCE(s.revision, 0)
	)`, session, machine, assistantwire.SessionPrepared).Scan(&granted)
	return granted, err
}

type taskSeatClosureKey struct{}

// WithTaskSeatClosure identifies the finished generation preparing a replacement.
func WithTaskSeatClosure(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, taskSeatClosureKey{}, at)
}

// PrepareTaskSession durably records the role, model and business intent
// before any native command. Reusing the same launch ID never starts another
// binding with modified options.
func (d *Store) PrepareTaskSession(ctx context.Context, binding assistantwire.SessionBinding) error {
	if binding.State != assistantwire.SessionPrepared || binding.LaunchID == "" || binding.LogicalID == "" ||
		binding.Intent.ID == "" || binding.Intent.Text == "" && len(binding.Intent.Images) == 0 {
		return errors.New("incomplete session binding")
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		var doneAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT done_at FROM todos WHERE id = $1`, binding.TodoID).Scan(&doneAt); err != nil {
			return err
		}
		if doneAt != nil {
			expected, ok := ctx.Value(taskSeatClosureKey{}).(time.Time)
			if !ok || !doneAt.Equal(expected) {
				return ErrTodoCompleted
			}
		}
		var epoch int
		err := tx.QueryRow(ctx, `SELECT revision FROM todo_supervision WHERE todo_id = $1`, binding.TodoID).Scan(&epoch)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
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
func (d *Store) UpdateTaskSession(ctx context.Context, binding assistantwire.SessionBinding, previous string) error {
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	tag, err := d.Exec(ctx, `UPDATE supervision_session_bindings SET binding = $4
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

func (d *Store) PendingTaskSessions(ctx context.Context, limit int) ([]assistantwire.SessionBinding, error) {
	rows, err := d.Query(ctx, `SELECT binding FROM supervision_session_bindings
		WHERE binding ->> 'state' IN ('prepared', 'ready')
		ORDER BY (binding ->> 'state' = 'ready') DESC, binding ->> 'prepared_at' DESC, launch_id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(row db.CollectableRow) (binding assistantwire.SessionBinding, err error) {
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

// TaskSeatLaunch reserves a native identity before a replacement can start.
// It lives beside prepared sessions and survives a Manager handover.
type TaskSeatLaunch struct {
	Agent TodoAgentRow `json:"agent"`
	// LaunchID is the prepared launch whose first input the Agent is owed. Its computer records the session under
	// it, also when the session's own ID is a different one.
	LaunchID string `json:"launch_id,omitempty"`
	// PlanID and PlanIndex name the plan task the launch is for. A message on the task has none.
	PlanID      string         `json:"plan_id,omitempty"`
	PlanIndex   int            `json:"plan_index,omitempty"`
	Causal      CausalLineage  `json:"causal,omitzero"`
	Previous    []TodoAgentRow `json:"previous,omitempty"`
	Role        string         `json:"assigned_role,omitempty"`
	ClosedAt    *time.Time     `json:"closed_at,omitempty"`
	CanSettleAt time.Time      `json:"can_settle_at"`
}

func (d *Store) BeginTaskSeatLaunch(ctx context.Context, launch TaskSeatLaunch) error {
	raw, err := json.Marshal(launch)
	if err != nil {
		return err
	}
	tag, err := d.Exec(ctx, `INSERT INTO supervision_session_bindings (launch_id, todo_id, binding)
		VALUES ('seat:' || $1, $1, $2) ON CONFLICT (launch_id) DO NOTHING`, launch.Agent.TodoID, string(raw))
	if err == nil && tag.RowsAffected() != 1 {
		return ErrBindingChanged
	}
	return err
}

func (d *Store) TaskSeatLaunch(ctx context.Context, todo string) (launch TaskSeatLaunch, err error) {
	var raw []byte
	err = d.QueryRow(ctx, `SELECT binding FROM supervision_session_bindings WHERE launch_id = 'seat:' || $1`, todo).Scan(&raw)
	if errors.Is(err, db.ErrNoRows) {
		return launch, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &launch)
	}
	return launch, err
}

// TaskSeatLaunches are the reserved launches whose outcome is still open.
func (d *Store) TaskSeatLaunches(ctx context.Context) ([]TaskSeatLaunch, error) {
	rows, err := d.Query(ctx, `SELECT binding FROM supervision_session_bindings
		WHERE launch_id >= 'seat:' AND launch_id < 'seat;' ORDER BY launch_id`)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(row db.CollectableRow) (launch TaskSeatLaunch, err error) {
		var raw []byte
		if err = row.Scan(&raw); err == nil {
			err = json.Unmarshal(raw, &launch)
		}
		return launch, err
	})
}

func (d *Store) EndTaskSeatLaunch(ctx context.Context, launch TaskSeatLaunch) error {
	_, err := d.Exec(ctx, `DELETE FROM supervision_session_bindings
		WHERE launch_id = 'seat:' || $1 AND binding -> 'agent' ->> 'session_id' = $2`, launch.Agent.TodoID, launch.Agent.SessionID)
	return err
}

// TaskSessionBinding reads the saved first input for one confirmed native launch.
func (d *Store) TaskSessionBinding(ctx context.Context, launchID string) (*assistantwire.SessionBinding, error) {
	var raw []byte
	err := d.QueryRow(ctx, `SELECT binding FROM supervision_session_bindings WHERE launch_id = $1`, launchID).Scan(&raw)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var b assistantwire.SessionBinding
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	return &b, nil
}
