package db

import (
	"context"
	"encoding/json"
	"errors"
)

const (
	agentNamesSetting     = "agent.naming.v1"
	todoAcceptanceSetting = "assistant.acceptance"
	todoStagesSetting     = "assistant.todo_stages"
)

func (d *DB) AgentName(ctx context.Context, machine, session string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM agent_names WHERE machine_id=$1 AND session_id=$2`, machine, session)
}

func (d *DB) AgentNames(ctx context.Context, machine string, sessions []string) (map[string]json.RawMessage, error) {
	ids, err := json.Marshal(sessions)
	if err != nil {
		return nil, err
	}
	return assistantRecords(ctx, d, `SELECT session_id, record FROM agent_names
		WHERE machine_id=$1 AND session_id IN (SELECT value FROM json_each($2))`, machine, string(ids))
}

func (d *DB) PutAgentName(ctx context.Context, machine, session, key string, value json.RawMessage) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO agent_names (machine_id, session_id, record) VALUES ($1,$2,$3)
			ON CONFLICT (machine_id, session_id) DO UPDATE SET record=excluded.record`, machine, session, value); err != nil {
			return err
		}
		return mirrorAssistantRecord(ctx, tx, agentNamesSetting, key, value)
	})
}

func (d *DB) TodoAcceptance(ctx context.Context, id string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM todo_acceptance WHERE todo_id=$1`, id)
}

func (d *DB) ActiveTodoAcceptance(ctx context.Context) (map[string]json.RawMessage, error) {
	return assistantRecords(ctx, d, `SELECT todo_id, record FROM todo_acceptance WHERE active = 1`)
}

// PutTodoAcceptance commits the caller's own decision ledger with its owner-facing ask.
func (d *DB) PutTodoAcceptance(ctx context.Context, id string, record, outside json.RawMessage) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		if err := putTodoRecord(ctx, tx, "todo_acceptance", id, record); err != nil {
			return err
		}
		if err := mirrorAssistantRecord(ctx, tx, todoAcceptanceSetting, id, record); err != nil {
			return err
		}
		if outside != nil {
			return putSettings(ctx, tx, "settings", []string{"assistant.outside_decisions"}, []json.RawMessage{outside})
		}
		return nil
	})
}

func (d *DB) TodoStage(ctx context.Context, id string) (json.RawMessage, error) {
	return assistantRecord(ctx, d, `SELECT record FROM todo_stages WHERE todo_id=$1`, id)
}

// InventoryTodoStages projects the stages for the todos being restored.
func (d *DB) InventoryTodoStages(ctx context.Context) (map[string]json.RawMessage, error) {
	return assistantRecords(ctx, d, `SELECT s.todo_id, s.record FROM todo_stages s JOIN todos t ON t.id = s.todo_id`)
}

func (d *DB) PutTodoStage(ctx context.Context, id string, record json.RawMessage) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		if err := putTodoRecord(ctx, tx, "todo_stages", id, record); err != nil {
			return err
		}
		return mirrorAssistantRecord(ctx, tx, todoStagesSetting, id, record)
	})
}

func putTodoRecord(ctx context.Context, tx *Tx, table, id string, record json.RawMessage) error {
	if record == nil {
		_, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE todo_id=$1`, id)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+table+` (todo_id, record) VALUES ($1,$2)
		ON CONFLICT (todo_id) DO UPDATE SET record=excluded.record`, id, record)
	return err
}

func assistantRecord(ctx context.Context, d *DB, query string, args ...any) (json.RawMessage, error) {
	var raw []byte
	err := d.QueryRow(ctx, query, args...).Scan(&raw)
	if errors.Is(err, ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

func assistantRecords(ctx context.Context, d *DB, query string, args ...any) (map[string]json.RawMessage, error) {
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

// Remove this mirror after the rollback release window. Changes from a rolled-back
// binary remain in settings; the normalized tables stay authoritative on roll-forward.
func mirrorAssistantRecord(ctx context.Context, tx *Tx, setting, id string, record json.RawMessage) error {
	return mirrorArchiveSetting(ctx, tx, setting, map[string]json.RawMessage{id: record})
}
