package db

import (
	"context"
	"errors"
	"time"
)

// ---- the Inbox's delivery ledger ----

// InboxDelivery is one rule's handling of one version of an item (table inbox_deliveries).
type InboxDelivery struct {
	RuleID, ItemID, Version            string
	Source, AdapterID, BatchKey, Trust string
	State, RunID                       string
	NotBefore                          time.Time
	LeaseUntil                         *time.Time
	Attempts                           int
	Reason, Outcome, OutcomeRef, Error string
	StartedAt, FinishedAt              *time.Time
	CreatedAt, UpdatedAt               time.Time
}

// InboxPlan is what the Inbox's consumers decided for a new item version: a declarative filing of the item, and the
// ledger rows written in the item's own transaction.
type InboxPlan struct {
	Archive    bool
	Tier       string // action, fyi or noise; "" keeps the item's
	Note       string // why, as the item's reason
	GateRuleID string // the rule that decided the filing
	Deliveries []InboxDelivery
}

const inboxDeliveryColumns = `rule_id, item_id, version, source, adapter_id, batch_key, trust, state, run_id, not_before,
	lease_until, attempts, reason, outcome, outcome_ref, error, started_at, finished_at, created_at, updated_at`

// A version is planned once: a row there already stays as it is.
const insertInboxDeliverySQL = `INSERT INTO inbox_deliveries (` + inboxDeliveryColumns + `)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
	ON CONFLICT (rule_id, item_id, version) DO NOTHING`

func queueInboxDeliveries(b *batch, rows []InboxDelivery) {
	for _, r := range rows {
		b.Queue(insertInboxDeliverySQL, r.values()...)
	}
}

// values are r's columns in inboxDeliveryColumns' order.
func (r InboxDelivery) values() []any {
	return []any{r.RuleID, r.ItemID, r.Version, r.Source, r.AdapterID, r.BatchKey, r.Trust, r.State, r.RunID,
		r.NotBefore, r.LeaseUntil, r.Attempts, r.Reason, r.Outcome, r.OutcomeRef, r.Error, r.StartedAt, r.FinishedAt,
		r.CreatedAt, r.UpdatedAt}
}

// AddInboxDelivery adds r unless its rule already has a row for that version, and returns the row it has.
func (d *DB) AddInboxDelivery(ctx context.Context, r InboxDelivery) (InboxDelivery, error) {
	var out InboxDelivery
	err := d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, insertInboxDeliverySQL, r.values()...); err != nil {
			return err
		}
		var err error
		out, err = scanInboxDelivery(tx.QueryRow(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
			WHERE rule_id = $1 AND item_id = $2 AND version = $3`, r.RuleID, r.ItemID, r.Version))
		return err
	})
	return out, err
}

// The pending row due longest among the rules asked for, unless its rule has as many running as it may.
const claimInboxDeliverySQL = `UPDATE inbox_deliveries SET state = 'running',
	run_id = CASE run_id WHEN '' THEN $3 ELSE run_id END, attempts = attempts + 1, lease_until = $2, started_at = $1,
	updated_at = $1
	WHERE rowid = (SELECT p.rowid FROM inbox_deliveries p WHERE p.state = 'pending' AND p.not_before <= $1
		AND p.rule_id IN (SELECT value FROM json_each($4))
		AND (SELECT count(*) FROM inbox_deliveries r WHERE r.state = 'running' AND r.rule_id = p.rule_id) < $5
		ORDER BY p.not_before LIMIT 1)
	RETURNING ` + inboxDeliveryColumns

// ClaimInboxDelivery starts the next attempt of the pending row of rules that is due longest, unless perRule of its
// rule are running, and returns it running under lease. runID names a row's first attempt and stays with it. It is one
// statement, so two managers never claim one row. ok is false when none is due.
func (d *DB) ClaimInboxDelivery(ctx context.Context, rules []string, perRule int, now, lease time.Time, runID string) (InboxDelivery, bool, error) {
	r, err := scanInboxDelivery(d.pool.writeRow(ctx, claimInboxDeliverySQL, now, lease, runID, rules, perRule))
	if errors.Is(err, ErrNoRows) {
		return InboxDelivery{}, false, nil
	}
	return r, err == nil, err
}

// SettleInboxDelivery records how the attempt r names (its attempts) ended: delivered, failed, uncertain, skipped, or
// pending again from r.NotBefore. A row put back to pending or on a later attempt meanwhile keeps what it says.
func (d *DB) SettleInboxDelivery(ctx context.Context, r InboxDelivery) error {
	_, err := d.pool.Exec(ctx, `UPDATE inbox_deliveries SET state = $5, reason = $6, outcome = $7, outcome_ref = $8,
		error = $9, not_before = $10, lease_until = NULL, finished_at = $11, updated_at = coalesce($11, $12)
		WHERE rule_id = $1 AND item_id = $2 AND version = $3 AND attempts = $4 AND state IN ('running', 'uncertain')`,
		r.RuleID, r.ItemID, r.Version, r.Attempts, r.State, r.Reason, r.Outcome, r.OutcomeRef, r.Error, r.NotBefore,
		r.FinishedAt, r.UpdatedAt)
	return err
}

// ExpireInboxDeliveries: a row still running past its lease lost its sender and may or may not have gone out, so it is
// uncertain. It says how many.
func (d *DB) ExpireInboxDeliveries(ctx context.Context, now time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE inbox_deliveries SET state = 'uncertain', lease_until = NULL,
		finished_at = $1, updated_at = $1 WHERE state = 'running' AND lease_until < $1`, now)
	return tag.RowsAffected(), err
}

// RetryInboxRun puts the failed and uncertain rows of run runID back to pending, due now, under the same run_id, and
// returns the run's rows as they are then: none when there is no such run.
func (d *DB) RetryInboxRun(ctx context.Context, runID string, now time.Time) ([]InboxDelivery, error) {
	var out []InboxDelivery
	err := d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE inbox_deliveries SET state = 'pending', not_before = $2, error = '',
			outcome = '', reason = '', finished_at = NULL, updated_at = $2
			WHERE run_id = $1 AND run_id <> '' AND state IN ('failed', 'uncertain')`, runID, now); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
			WHERE run_id = $1 AND run_id <> ''`, runID)
		if err != nil {
			return err
		}
		out, err = CollectRows(rows, scanInboxDelivery)
		return err
	})
	return out, err
}

// NextInboxDelivery is when the first pending row is due; ok is false when none waits.
func (d *DB) NextInboxDelivery(ctx context.Context) (time.Time, bool, error) {
	var at *time.Time
	err := d.pool.QueryRow(ctx, `SELECT min(not_before) FROM inbox_deliveries WHERE state = 'pending'`).Scan(&at)
	if err != nil || at == nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// InboxPausedRules is how many rules are paused.
func (d *DB) InboxPausedRules(ctx context.Context) (int, error) {
	var n int
	err := d.pool.QueryRow(ctx, `SELECT count(*) FROM inbox_rule_state WHERE paused_at IS NOT NULL`).Scan(&n)
	return n, err
}

// InboxDeliveriesOf are the rows of the items ids, every version of them.
func (d *DB) InboxDeliveriesOf(ctx context.Context, ids []string) ([]InboxDelivery, error) {
	return d.inboxDeliveries(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
		WHERE item_id IN (SELECT value FROM json_each($1))`, ids)
}

// InboxRuleDeliveries are a rule's latest rows, newest first.
func (d *DB) InboxRuleDeliveries(ctx context.Context, ruleID string, limit int) ([]InboxDelivery, error) {
	return d.inboxDeliveries(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
		WHERE rule_id = $1 ORDER BY created_at DESC LIMIT $2`, ruleID, limit)
}

func (d *DB) inboxDeliveries(ctx context.Context, query string, args ...any) ([]InboxDelivery, error) {
	rows, err := d.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, scanInboxDelivery)
}

func scanInboxDelivery(row CollectableRow) (InboxDelivery, error) {
	var r InboxDelivery
	err := row.Scan(&r.RuleID, &r.ItemID, &r.Version, &r.Source, &r.AdapterID, &r.BatchKey, &r.Trust, &r.State,
		&r.RunID, &r.NotBefore, &r.LeaseUntil, &r.Attempts, &r.Reason, &r.Outcome, &r.OutcomeRef, &r.Error,
		&r.StartedAt, &r.FinishedAt, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// PurgeInboxDeliveries deletes the delivered and skipped rows made before settledBefore and the failed and uncertain
// ones made before attentionBefore; a row still owed something stays.
func (d *DB) PurgeInboxDeliveries(ctx context.Context, settledBefore, attentionBefore time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `DELETE FROM inbox_deliveries WHERE created_at < $1
		AND (state IN ('delivered', 'skipped') OR state IN ('failed', 'uncertain') AND created_at < $2)`,
		settledBefore, attentionBefore)
	return tag.RowsAffected(), err
}
