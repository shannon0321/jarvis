package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"maps"
	"slices"
	"time"
)

// CommitTodoAnswer accepts one complete manual answer: its decisions, durable delivery settings and to-do completion
// commit together, before any message is sent. A to-do deleted after the answer's claim stays deleted; its answer
// still enters the delivery settings, without recreating its ledger. Returned decisions are only the newly inserted ones.
func (d *Store) CommitTodoAnswer(ctx context.Context, id string, decisions []TodoDecisionRow, settings map[string]any, c Close, at time.Time) (*TodoRow, []TodoDecisionRow, error) {
	if len(decisions) == 0 {
		return nil, nil, errors.New("an answer must contain decisions")
	}
	for _, r := range decisions {
		if r.TodoID != id || r.Source != DecisionManual || r.SupersedesID != "" {
			return nil, nil, errors.New("an answer must contain manual decisions of the same to-do")
		}
	}
	keys := slices.Sorted(maps.Keys(settings))
	raws := make([][]byte, len(keys))
	for i, key := range keys {
		if db.IsHubKey(key) {
			return nil, nil, fmt.Errorf("answer settings: %s is a hub key", key)
		}
		raw, err := json.Marshal(settings[key])
		if err != nil {
			return nil, nil, err
		}
		raws[i] = raw
	}
	var row *TodoRow
	var inserted []TodoDecisionRow
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		var cur TodoRow
		err := tx.QueryRow(ctx, `SELECT `+todoColumns+` FROM todos WHERE id = $1`, id).Scan(todoDest(&cur)...)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		if err == nil {
			if cur.Kind == KindConcern && cur.DoneAt == nil {
				return ErrConcernUnreported
			}
			for _, r := range decisions {
				tag, err := tx.Exec(ctx, `INSERT INTO todo_decisions
						(id, todo_id, question, choice, reason, source, source_machine, source_session, source_message, created_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
					ON CONFLICT (todo_id, source_message, question) WHERE source_message <> '' DO NOTHING`,
					r.ID, r.TodoID, r.Question, r.Choice, r.Reason, r.Source, r.SourceMachine, r.SourceSession, r.SourceMessage, r.CreatedAt)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 0 {
					inserted = append(inserted, r)
				}
			}
			if c.Apply(&cur, at) {
				if err := closeTodoTx(ctx, tx, cur, c, at); err != nil {
					return err
				}
			}
			row = &cur
		}
		for i, key := range keys {
			if _, err := tx.Exec(ctx, `INSERT INTO `+d.SettingsTable()+` (key, value, updated_at) VALUES ($1, $2, persona_now())
				ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = persona_now()`, key, string(raws[i])); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return row, inserted, nil
}
