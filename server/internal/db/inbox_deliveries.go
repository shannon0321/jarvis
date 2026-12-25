package db

import (
	"context"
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
		b.Queue(insertInboxDeliverySQL, r.RuleID, r.ItemID, r.Version, r.Source, r.AdapterID, r.BatchKey, r.Trust,
			r.State, r.RunID, r.NotBefore, r.LeaseUntil, r.Attempts, r.Reason, r.Outcome, r.OutcomeRef, r.Error,
			r.StartedAt, r.FinishedAt, r.CreatedAt, r.UpdatedAt)
	}
}

// SettleInboxDelivery records how the row r names ended (its finished_at is r's).
func (d *DB) SettleInboxDelivery(ctx context.Context, r InboxDelivery) error {
	_, err := d.pool.Exec(ctx, `UPDATE inbox_deliveries SET state = $4, reason = $5, outcome = $6, outcome_ref = $7,
		error = $8, lease_until = NULL, finished_at = $9, updated_at = $9
		WHERE rule_id = $1 AND item_id = $2 AND version = $3`,
		r.RuleID, r.ItemID, r.Version, r.State, r.Reason, r.Outcome, r.OutcomeRef, r.Error, r.FinishedAt)
	return err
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
	return CollectRows(rows, func(row CollectableRow) (InboxDelivery, error) {
		var r InboxDelivery
		err := row.Scan(&r.RuleID, &r.ItemID, &r.Version, &r.Source, &r.AdapterID, &r.BatchKey, &r.Trust, &r.State,
			&r.RunID, &r.NotBefore, &r.LeaseUntil, &r.Attempts, &r.Reason, &r.Outcome, &r.OutcomeRef, &r.Error,
			&r.StartedAt, &r.FinishedAt, &r.CreatedAt, &r.UpdatedAt)
		return r, err
	})
}

// PurgeInboxDeliveries deletes the delivered and skipped rows made before settledBefore and the failed and uncertain
// ones made before attentionBefore; a row still owed something stays.
func (d *DB) PurgeInboxDeliveries(ctx context.Context, settledBefore, attentionBefore time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `DELETE FROM inbox_deliveries WHERE created_at < $1
		AND (state IN ('delivered', 'skipped') OR state IN ('failed', 'uncertain') AND created_at < $2)`,
		settledBefore, attentionBefore)
	return tag.RowsAffected(), err
}
