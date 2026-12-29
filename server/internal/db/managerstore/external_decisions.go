package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strconv"
	"strings"
	"time"
)

// External decisions: decisions an authorized collector raises for the owner over HTTP (assistant/decisions), one row
// per (source, dedupe_key). The domain owns every state transition; this file only reads and writes the rows, the
// writes inside one immediate transaction.

// ExternalDecision is one row of external_decisions.
type ExternalDecision struct {
	ID                 string
	Source             string
	DedupeKey          string
	StateHash          string
	State              string
	Epoch              int64
	Card               json.RawMessage
	Payload            json.RawMessage
	TodoID             string
	ExternalRef        string
	ResumePolicy       string
	InboxItemID        string
	ReopenOnChange     bool
	ActionID           string
	CustomText         string
	Note               string
	SnoozeUntil        *time.Time
	ResolvedAt         *time.Time
	DispatchStatus     string
	DispatchedAt       *time.Time
	OutcomeSummary     string
	Evidence           json.RawMessage
	ClosedAt           *time.Time
	WithdrawResolution string
	ResumeStatus       string
	ResumeDeliveryID   string
	ResumeTarget       string
	ResumedAt          *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// ResumeTimes keeps the resolution and closure separate. An unanswered,
// withdrawn decision has no owner resolution time.
func (r ExternalDecision) ResumeTimes() (resolved, closed string) {
	if r.ResolvedAt != nil {
		resolved = r.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	if r.ClosedAt != nil {
		closed = r.ClosedAt.UTC().Format(time.RFC3339Nano)
	}
	return
}

const externalDecisionColumns = `id, source, dedupe_key, state_hash, state, epoch, card_json, payload_json, todo_id,
	external_ref, resume_policy, inbox_item_id, reopen_on_change, action_id, custom_text, note, snooze_until, resolved_at,
	dispatch_status, dispatched_at, outcome_summary, evidence_json, closed_at, withdraw_resolution, resume_status,
	resume_delivery_id, resume_target, resumed_at, created_at, updated_at`

func scanExternalDecision(row db.Row) (ExternalDecision, bool, error) {
	var r ExternalDecision
	var card, payload, evidence string
	var reopen int
	err := row.Scan(&r.ID, &r.Source, &r.DedupeKey, &r.StateHash, &r.State, &r.Epoch, &card, &payload, &r.TodoID,
		&r.ExternalRef, &r.ResumePolicy, &r.InboxItemID, &reopen, &r.ActionID, &r.CustomText, &r.Note, &r.SnoozeUntil, &r.ResolvedAt,
		&r.DispatchStatus, &r.DispatchedAt, &r.OutcomeSummary, &evidence, &r.ClosedAt, &r.WithdrawResolution,
		&r.ResumeStatus, &r.ResumeDeliveryID, &r.ResumeTarget, &r.ResumedAt, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return ExternalDecision{}, false, nil
	}
	if err != nil {
		return ExternalDecision{}, false, err
	}
	r.Card, r.Evidence, r.ReopenOnChange = json.RawMessage(card), json.RawMessage(evidence), reopen != 0
	if payload != "" {
		r.Payload = json.RawMessage(payload)
	}
	return r, true, nil
}

func scanExternalDecisions(rows db.Rows, err error) ([]ExternalDecision, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExternalDecision{}
	for rows.Next() {
		r, _, err := scanExternalDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func externalDecisionArgs(r ExternalDecision) []any {
	return []any{r.ID, r.Source, r.DedupeKey, r.StateHash, r.State, r.Epoch, jsonText(r.Card, "{}"),
		jsonText(r.Payload, ""), r.TodoID, r.ExternalRef, r.ResumePolicy, r.InboxItemID, boolInt(r.ReopenOnChange),
		r.ActionID, r.CustomText, r.Note, r.SnoozeUntil, r.ResolvedAt, r.DispatchStatus, r.DispatchedAt, r.OutcomeSummary,
		jsonText(r.Evidence, "[]"), r.ClosedAt, r.WithdrawResolution, r.ResumeStatus, r.ResumeDeliveryID, r.ResumeTarget,
		r.ResumedAt, r.CreatedAt, r.UpdatedAt}
}

// DecisionTx reads and writes external decisions inside one immediate write transaction.
type DecisionTx struct {
	ctx context.Context
	tx  *db.Tx
}

// DecisionTransaction runs fn in one immediate write transaction: every read in it sees the rows fn writes.
func (d *Store) DecisionTransaction(ctx context.Context, fn func(*DecisionTx) error) error {
	return d.Transaction(ctx, func(tx *db.Tx) error { return fn(&DecisionTx{ctx: ctx, tx: tx}) })
}

// Decision reads one decision by id.
func (t *DecisionTx) Decision(id string) (ExternalDecision, bool, error) {
	return scanExternalDecision(t.tx.QueryRow(t.ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE id = $1`, id))
}

// DecisionByKey reads the decision a source raised under dedupeKey.
func (t *DecisionTx) DecisionByKey(source, dedupeKey string) (ExternalDecision, bool, error) {
	return scanExternalDecision(t.tx.QueryRow(t.ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE source = $1 AND dedupe_key = $2`, source, dedupeKey))
}

// InsertDecision stores a new decision; its id and (source, dedupe_key) must be unused.
func (t *DecisionTx) InsertDecision(r ExternalDecision) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO external_decisions (`+externalDecisionColumns+`) VALUES ($1, $2, $3, $4,
		$5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27,
		$28, $29, $30)`, externalDecisionArgs(r)...)
	return err
}

// UpdateDecision replaces every mutable column of the decision with id r.ID.
func (t *DecisionTx) UpdateDecision(r ExternalDecision) error {
	res, err := t.tx.Exec(t.ctx, `UPDATE external_decisions SET state_hash = $4, state = $5, epoch = $6,
		card_json = $7, payload_json = $8, todo_id = $9, external_ref = $10, resume_policy = $11, inbox_item_id = $12,
		reopen_on_change = $13, action_id = $14, custom_text = $15, note = $16, snooze_until = $17, resolved_at = $18,
		dispatch_status = $19, dispatched_at = $20, outcome_summary = $21, evidence_json = $22, closed_at = $23,
		withdraw_resolution = $24, resume_status = $25, resume_delivery_id = $26, resume_target = $27,
		resumed_at = $28, updated_at = $30
		WHERE id = $1 AND source = $2 AND dedupe_key = $3`, externalDecisionArgs(r)...)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return db.ErrNoRows
	}
	return nil
}

// ExternalDecision reads one decision by id outside a write transaction.
func (d *Store) ExternalDecision(ctx context.Context, id string) (ExternalDecision, bool, error) {
	return scanExternalDecision(d.QueryRow(ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE id = $1`, id))
}

// ExternalDecisionByKey reads the decision a source raised under dedupeKey outside a write transaction.
func (d *Store) ExternalDecisionByKey(ctx context.Context, source, dedupeKey string) (ExternalDecision, bool, error) {
	return scanExternalDecision(d.QueryRow(ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE source = $1 AND dedupe_key = $2`, source, dedupeKey))
}

// ExternalDecisions returns all requested open states and at most closedLimit recent history rows.
// The history window must never displace work that is still awaiting an answer.
func (d *Store) ExternalDecisions(ctx context.Context, states []string, closedSince time.Time, closedLimit int) ([]ExternalDecision, error) {
	args := []any{closedSince, closedLimit}
	marks := make([]string, 0, len(states))
	for _, s := range states {
		args = append(args, s)
		marks = append(marks, "$"+strconv.Itoa(len(args)))
	}
	where := `id IN (SELECT id FROM external_decisions WHERE closed_at >= $1
		ORDER BY updated_at DESC, id LIMIT $2)`
	if len(marks) > 0 {
		where = "state IN (" + strings.Join(marks, ", ") + ") OR " + where
	}
	return scanExternalDecisions(d.Query(ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE `+where+` ORDER BY updated_at DESC, id`, args...))
}

// DueExternalDecisions lists, oldest change first, the decisions whose main-conversation dispatch or to-do resume
// waits to be delivered; at most limit.
func (d *Store) DueExternalDecisions(ctx context.Context, limit int) ([]ExternalDecision, error) {
	return scanExternalDecisions(d.Query(ctx, `SELECT `+externalDecisionColumns+` FROM external_decisions
		WHERE dispatch_status = 'pending' OR resume_status = 'pending' ORDER BY updated_at, id LIMIT $1`, limit))
}

// ExternalDecisionTodos are the to-dos the decisions naming externalRef were bound to, the latest binding first.
func (d *Store) ExternalDecisionTodos(ctx context.Context, externalRef string) ([]string, error) {
	rows, err := d.Query(ctx, `SELECT todo_id FROM external_decisions WHERE external_ref = $1 AND todo_id <> ''
		ORDER BY updated_at DESC, id LIMIT 20`, externalRef)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (string, error) { return db.RowTo[string](r) })
}

// jsonText is raw as stored text, or empty when raw holds nothing.
func jsonText(raw json.RawMessage, empty string) string {
	if len(raw) == 0 {
		return empty
	}
	return string(raw)
}

// boolInt is b as SQLite stores a boolean.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
