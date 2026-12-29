package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
)

func (d *Store) AgentName(ctx context.Context, machine, session string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM agent_names WHERE machine_id=$1 AND session_id=$2`, machine, session)
}

func (d *Store) AgentNames(ctx context.Context, machine string, sessions []string) (map[string]json.RawMessage, error) {
	ids, err := json.Marshal(sessions)
	if err != nil {
		return nil, err
	}
	return assistantRecords(ctx, d, `SELECT session_id, record FROM agent_names
		WHERE machine_id=$1 AND session_id IN (SELECT value FROM json_each($2))`, machine, string(ids))
}

func (d *Store) PutAgentName(ctx context.Context, machine, session, _ string, value json.RawMessage) error {
	_, err := d.Exec(ctx, `INSERT INTO agent_names (machine_id, session_id, record) VALUES ($1,$2,$3)
		ON CONFLICT (machine_id, session_id) DO UPDATE SET record=excluded.record`, machine, session, value)
	return err
}

func (d *Store) TodoAcceptance(ctx context.Context, id string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM todo_acceptance WHERE todo_id=$1`, id)
}

func (d *Store) ActiveTodoAcceptance(ctx context.Context) (map[string]json.RawMessage, error) {
	return assistantRecords(ctx, d, `SELECT todo_id, record FROM todo_acceptance WHERE active = 1`)
}

// PutTodoAcceptance commits the caller's own decision ledger with its owner-facing ask.
func (d *Store) PutTodoAcceptance(ctx context.Context, id string, record, outside json.RawMessage) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := putTodoRecord(ctx, tx, "todo_acceptance", id, record); err != nil {
			return err
		}
		if outside != nil {
			return db.PutSettingsTx(ctx, tx, "settings", []string{"assistant.outside_decisions"}, []json.RawMessage{outside})
		}
		return nil
	})
}

func (d *Store) TodoStage(ctx context.Context, id string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM todo_stages WHERE todo_id=$1`, id)
}

// InventoryTodoStages projects the stages for the todos being restored.
func (d *Store) InventoryTodoStages(ctx context.Context) (map[string]json.RawMessage, error) {
	return assistantRecords(ctx, d, `SELECT s.todo_id, s.record FROM todo_stages s JOIN todos t ON t.id = s.todo_id`)
}

func (d *Store) PutTodoStage(ctx context.Context, id string, record json.RawMessage) error {
	return putTodoRecord(ctx, d, "todo_stages", id, record)
}

func putTodoRecord(ctx context.Context, q db.Execer, table, id string, record json.RawMessage) error {
	if record == nil {
		_, err := q.Exec(ctx, `DELETE FROM `+table+` WHERE todo_id=$1`, id)
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO `+table+` (todo_id, record) VALUES ($1,$2)
		ON CONFLICT (todo_id) DO UPDATE SET record=excluded.record`, id, record)
	return err
}

func assistantRecord(ctx context.Context, d *Store, query string, args ...any) (json.RawMessage, error) {
	var raw []byte
	err := d.QueryRow(ctx, query, args...).Scan(&raw)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

func assistantRecords(ctx context.Context, d *Store, query string, args ...any) (map[string]json.RawMessage, error) {
	rows, err := d.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := map[string]json.RawMessage{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		records[id] = raw
	}
	return records, rows.Err()
}
