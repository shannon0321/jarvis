package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	InboxAgentHourlyLimit = 60
	InboxMainHourlyLimit  = 30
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
	RuleDigest                         string
	OmittedCount                       int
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
	lease_until, attempts, reason, outcome, outcome_ref, error, started_at, finished_at, created_at, updated_at,
	rule_digest, omitted_count`

// A version is planned once: a row there already stays as it is.
const insertInboxDeliverySQL = `INSERT INTO inbox_deliveries (` + inboxDeliveryColumns + `)
	WITH admission(full) AS (
		SELECT $8 = 'pending' AND $21 <> '' AND
			(SELECT count(*) FROM inbox_deliveries WHERE rule_id = $1 AND state = 'pending') >= 200
	)
	SELECT $1, $2, $3, $4, $5, $6, $7, CASE WHEN full THEN 'skipped' ELSE $8 END,
		$9, $10, $11, $12, CASE WHEN full THEN 'backlog' ELSE $13 END, $14, $15, $16, $17,
		CASE WHEN full THEN $19 ELSE $18 END, $19, $20, $21, $22 FROM admission WHERE true
	ON CONFLICT (rule_id, item_id, version) DO NOTHING`

func queueInboxDeliveries(b *db.Batch, rows []InboxDelivery) {
	for _, r := range rows {
		b.Queue(insertInboxDeliverySQL, r.values()...)
	}
}

// values are r's columns in inboxDeliveryColumns' order.
func (r InboxDelivery) values() []any {
	return []any{r.RuleID, r.ItemID, r.Version, r.Source, r.AdapterID, r.BatchKey, r.Trust, r.State, r.RunID,
		r.NotBefore, r.LeaseUntil, r.Attempts, r.Reason, r.Outcome, r.OutcomeRef, r.Error, r.StartedAt, r.FinishedAt,
		r.CreatedAt, r.UpdatedAt, r.RuleDigest, r.OmittedCount}
}

// InboxBatchRule carries the approved definition and the limits used inside the claim transaction.
type InboxBatchRule struct {
	ID, Digest                   string
	MaxBatch, Concurrent, Hourly int
	Window, Cron, Agent          bool
}

const inboxBatchRules = `SELECT value->>'ID' AS id, value->>'Digest' AS digest, value->>'MaxBatch' AS cap,
	value->>'Concurrent' AS parallel, value->>'Hourly' AS hourly, value->>'Window' AS windowed,
	value->>'Cron' AS cron, value->>'Agent' AS agent FROM json_each($1)`

// Compare the effects of the approved definition, excluding its display metadata.
const inboxApprovedDigest = `SELECT persona_sha256(json_remove(body, '$.meta')) FROM extension_bricks
	WHERE kind = 'hook' AND id = p.rule_id AND body <> '' AND approved_digest = digest`

// Group new arrivals by coalescing key and retries by run ID. A large window batch can become eligible early.
const nextInboxBatchSQL = `WITH rules AS (` + inboxBatchRules + `),
	running AS MATERIALIZED (SELECT rule_id, count(DISTINCT run_id) AS n FROM inbox_deliveries WHERE state = 'running' GROUP BY rule_id)
	SELECT p.rule_id, p.batch_key, p.run_id, rules.cap, rules.windowed, rules.cron, rules.agent, rules.hourly
	FROM inbox_deliveries p JOIN rules ON p.rule_id = rules.id AND p.rule_digest = rules.digest
	LEFT JOIN running r ON r.rule_id = p.rule_id
	LEFT JOIN inbox_rule_state s ON s.rule_id = p.rule_id
	WHERE p.state = 'pending' AND s.paused_at IS NULL AND coalesce(r.n, 0) < rules.parallel
		AND coalesce((SELECT sum(n) FROM running), 0) < $3
		AND (p.rule_digest = '' OR NOT EXISTS (SELECT 1 FROM extension_bricks b
			WHERE b.kind = 'hook' AND b.id IN (p.rule_id, '*') AND b.paused = 1))
	GROUP BY p.rule_id, p.batch_key, p.run_id
	HAVING min(p.not_before) <= $2 OR (p.run_id = '' AND rules.windowed AND count(*) >= rules.cap)
	ORDER BY min(p.not_before), p.rule_id, p.batch_key, p.run_id LIMIT 1`

// ClaimInboxBatch reserves work and its hourly allowance on the same serialized writer. Due cron rows
// beyond the newest cap settle in this transaction, including rows committed late for a consumed tick.
func (d *Store) ClaimInboxBatch(ctx context.Context, rules []InboxBatchRule, maxRunning int, now, lease time.Time, runID string) ([]InboxDelivery, error) {
	config, err := json.Marshal(rules)
	if err != nil {
		return nil, err
	}
	var claimed []InboxDelivery
	err = d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE inbox_deliveries AS p
			SET state = 'skipped', reason = 'rule_removed', finished_at = $1, updated_at = $1
			WHERE state = 'pending' AND rule_digest <> '' AND rule_digest IS NOT (`+inboxApprovedDigest+`)`, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `WITH rules AS (`+inboxBatchRules+`)
			UPDATE inbox_deliveries AS d SET state = 'skipped', reason = 'batch_cap',
			finished_at = $2, updated_at = $2 WHERE d.state = 'pending' AND d.run_id = '' AND d.rule_digest <> ''
			AND EXISTS (SELECT 1 FROM rules WHERE id = d.rule_id AND digest = d.rule_digest AND cron)
			AND EXISTS (SELECT 1 FROM inbox_run_attempts a WHERE a.rule_id = d.rule_id AND a.batch_key = d.batch_key
				AND a.cron = 1 AND a.started_at >= d.not_before)`, json.RawMessage(config), now); err != nil {
			return err
		}
		for {
			var rule, key, priorRun string
			var cap, hourly int
			var window, cron, agent bool
			err := tx.QueryRow(ctx, nextInboxBatchSQL, json.RawMessage(config), now, maxRunning).
				Scan(&rule, &key, &priorRun, &cap, &window, &cron, &agent, &hourly)
			if errors.Is(err, db.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			run := runID
			if priorRun != "" {
				run = priorRun
			}
			var skip string
			if hourly > 0 {
				if err := tx.QueryRow(ctx, `SELECT CASE
					WHEN (SELECT count(*) FROM inbox_run_attempts WHERE rule_id = $1 AND started_at > $2) >= $3
						OR ($4 AND (SELECT count(*) FROM inbox_run_attempts WHERE agent = 1 AND started_at > $2) >= $5)
						THEN 'quota' ELSE '' END`, rule, now.Add(-time.Hour), hourly, agent, InboxAgentHourlyLimit).
					Scan(&skip); err != nil {
					return err
				}
			}
			claimed, err = claimInboxRows(ctx, tx, rule, key, priorRun, run, cap, window, cron, skip, now, lease)
			if err != nil {
				return err
			}
			if len(claimed) == 0 {
				continue // settled a skipped cohort; look for the next eligible one
			}
			if hourly > 0 {
				_, err = tx.Exec(ctx, `INSERT INTO inbox_run_attempts (rule_id, batch_key, started_at, agent, cron)
					VALUES ($1, $2, $3, $4, $5)`, rule, key, now, agent, cron && priorRun == "")
			}
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// admitInboxMain reserves the synchronous push's allowance in the item's own transaction.
func admitInboxMain(ctx context.Context, tx *db.Tx, rec *InboxHTTPIngest, rows []InboxDelivery) error {
	if rec.MainStatus != "pending" {
		return nil
	}
	var limited bool
	err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM inbox_http_ingests WHERE source = $1 AND created_at > $2
			AND main_status <> 'skipped' AND main_error_code <> $3) >= $4 OR
		(SELECT count(*) FROM inbox_run_attempts WHERE agent = 1 AND started_at > $2) >= $5`,
		rec.Source, rec.CreatedAt.Add(-time.Hour), assistantwire.CodeInboxRateLimited, InboxMainHourlyLimit, InboxAgentHourlyLimit).Scan(&limited)
	if err != nil {
		return err
	}
	if !limited {
		_, err := tx.Exec(ctx, `INSERT INTO inbox_run_attempts (rule_id, batch_key, started_at, agent, cron)
			VALUES ($1, $2, $3, 1, 0)`, assistantwire.InboxRuleDeliverToMain, rec.Source, rec.CreatedAt)
		return err
	}
	rec.MainStatus, rec.MainErrorCode = "failed", assistantwire.CodeInboxRateLimited
	for i := range rows {
		r := &rows[i]
		if r.RuleID == assistantwire.InboxRuleDeliverToMain {
			r.State, r.Reason = "skipped", "quota"
			r.StartedAt, r.LeaseUntil, r.FinishedAt, r.Attempts = nil, nil, &rec.CreatedAt, 0
		}
	}
	return nil
}

func claimInboxRows(ctx context.Context, tx *db.Tx, rule, key, priorRun, run string, cap int, window, cron bool, skip string, now, lease time.Time) ([]InboxDelivery, error) {
	rows, err := tx.Query(ctx, `WITH ranked AS MATERIALIZED (
		SELECT rowid, row_number() OVER (
			ORDER BY CASE WHEN NOT $5 AND NOT $7 THEN not_before END, created_at DESC, rowid DESC
		) AS rank, count(*) OVER () AS total
		FROM inbox_deliveries WHERE state = 'pending' AND rule_id = $1 AND batch_key = $2 AND run_id = $3
			AND (not_before <= $4 OR ($5 AND $3 = ''))
	), chosen AS MATERIALIZED (
		SELECT rowid, CASE WHEN $6 <> '' THEN $6 WHEN $7 AND rank > $8 THEN 'batch_cap' ELSE '' END AS skip,
			CASE WHEN $7 AND $3 = '' THEN max(total - $8, 0) ELSE 0 END AS omitted
		FROM ranked WHERE rank <= $8 OR $7 OR $6 <> ''
	)
	UPDATE inbox_deliveries AS d SET state = CASE WHEN c.skip = '' THEN 'running' ELSE 'skipped' END,
		reason = c.skip, run_id = CASE WHEN c.skip = '' THEN $9 ELSE d.run_id END,
		attempts = d.attempts + (c.skip = ''), lease_until = CASE WHEN c.skip = '' THEN $10 END,
		started_at = CASE WHEN c.skip = '' THEN $4 ELSE d.started_at END,
		finished_at = CASE WHEN c.skip <> '' THEN $4 END, updated_at = $4,
		omitted_count = CASE WHEN $3 = '' THEN c.omitted ELSE d.omitted_count END
	FROM chosen c WHERE d.rowid = c.rowid RETURNING `+inboxDeliveryColumns,
		rule, key, priorRun, now, window, skip, cron, cap, run, lease)
	if err != nil {
		return nil, err
	}
	out, err := db.CollectRows(rows, scanInboxDelivery)
	return slices.DeleteFunc(out, func(r InboxDelivery) bool { return r.State != "running" }), err
}

// AddInboxDelivery adds r unless its rule already has a row for that version, and returns the row it has.
func (d *Store) AddInboxDelivery(ctx context.Context, r InboxDelivery) (InboxDelivery, error) {
	var out InboxDelivery
	err := d.Transaction(ctx, func(tx *db.Tx) error {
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

// SettleInboxDelivery records how the attempt r names (its attempts) ended: delivered, failed, uncertain, skipped, or
// pending again from r.NotBefore. A row put back to pending or on a later attempt meanwhile keeps what it says.
func (d *Store) SettleInboxDelivery(ctx context.Context, r InboxDelivery) error {
	_, err := settleInboxRow(ctx, d, r, true)
	return err
}

func settleInboxRow(ctx context.Context, writer interface {
	Exec(context.Context, string, ...any) (db.Result, error)
}, r InboxDelivery, allowExpired bool) (db.Result, error) {
	return writer.Exec(ctx, `UPDATE inbox_deliveries SET state = $5, reason = $6, outcome = $7, outcome_ref = $8,
		error = $9, not_before = $10, lease_until = NULL, finished_at = $11, updated_at = coalesce($11, $12)
		WHERE rule_id = $1 AND item_id = $2 AND version = $3 AND attempts = $4
			AND (state = 'running' OR ($13 AND state = 'uncertain'))`,
		r.RuleID, r.ItemID, r.Version, r.Attempts, r.State, r.Reason, r.Outcome, r.OutcomeRef, r.Error, r.NotBefore,
		r.FinishedAt, r.UpdatedAt, allowExpired)
}

// SettleInboxBatch records one result per item and one breaker transition per handler attempt.
func (d *Store) SettleInboxBatch(ctx context.Context, rows []InboxDelivery, breaker int) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		var counted *InboxDelivery
		for _, r := range rows {
			tag, err := settleInboxRow(ctx, tx, r, r.RuleDigest == "")
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 && r.RuleDigest != "" && r.State != "skipped" {
				counted = &r
			}
		}
		if counted != nil {
			return countInboxResult(ctx, tx, counted.RuleID, counted.Error, counted.UpdatedAt, breaker)
		}
		return nil
	})
}

func countInboxResult(ctx context.Context, tx *db.Tx, rule, detail string, now time.Time, breaker int) error {
	_, err := tx.Exec(ctx, `INSERT INTO inbox_rule_state (rule_id, failures, updated_at)
		VALUES ($1, ($2 <> ''), $3) ON CONFLICT (rule_id) DO UPDATE SET
		failures = CASE WHEN $2 = '' THEN 0 ELSE failures + 1 END,
		paused_at = CASE WHEN $2 <> '' AND failures + 1 >= $4 THEN $3 END,
		paused_by = CASE WHEN $2 <> '' AND failures + 1 >= $4 THEN 'breaker' ELSE '' END,
		paused_reason = CASE WHEN $2 <> '' AND failures + 1 >= $4 THEN $2 ELSE '' END,
		updated_at = $3 WHERE paused_at IS NULL`, rule, detail, now, breaker)
	return err
}

// SetInboxRulePaused applies the owner's emergency overlay. Resuming also resets the breaker.
func (d *Store) SetInboxRulePaused(ctx context.Context, rule string, paused bool, now time.Time) error {
	if !paused {
		_, err := d.Exec(ctx, `DELETE FROM inbox_rule_state WHERE rule_id = $1`, rule)
		return err
	}
	_, err := d.Exec(ctx, `INSERT INTO inbox_rule_state (rule_id, paused_at, paused_by, updated_at)
		VALUES ($1, $2, 'owner', $2) ON CONFLICT (rule_id) DO UPDATE SET
		paused_at = $2, paused_by = 'owner', paused_reason = '', updated_at = $2`, rule, now)
	return err
}

// ExpireInboxDeliveries: a row still running past its lease lost its sender and may or may not have gone out, so it is
// uncertain. It says how many.
func (d *Store) ExpireInboxDeliveries(ctx context.Context, now time.Time, breaker int) (int64, error) {
	var n int64
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE inbox_deliveries SET state = 'uncertain', lease_until = NULL,
			finished_at = $1, updated_at = $1 WHERE state = 'running' AND lease_until < $1
			RETURNING rule_id, run_id, rule_digest`, now)
		if err != nil {
			return err
		}
		type expiry struct{ rule, run, digest string }
		expired, err := db.CollectRows(rows, func(row db.CollectableRow) (expiry, error) {
			var e expiry
			err := row.Scan(&e.rule, &e.run, &e.digest)
			return e, err
		})
		if err != nil {
			return err
		}
		n = int64(len(expired))
		seen := map[string]bool{}
		for _, e := range expired {
			if e.digest != "" && !seen[e.run] {
				if err := countInboxResult(ctx, tx, e.rule, "delivery lease expired", now, breaker); err != nil {
					return err
				}
				seen[e.run] = true
			}
		}
		return nil
	})
	return n, err
}

// RetryInboxRun puts the failed and uncertain rows of run runID back to pending, due now, under the same run_id, and
// returns the run's rows as they are then: none when there is no such run.
func (d *Store) RetryInboxRun(ctx context.Context, runID string, now time.Time) ([]InboxDelivery, error) {
	var out []InboxDelivery
	err := d.Transaction(ctx, func(tx *db.Tx) error {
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
		out, err = db.CollectRows(rows, scanInboxDelivery)
		return err
	})
	return out, err
}

// NextInboxDelivery is when the first pending row is due; ok is false when none waits.
func (d *Store) NextInboxDelivery(ctx context.Context) (time.Time, bool, error) {
	var at *time.Time
	err := d.QueryRow(ctx, `SELECT min(not_before) FROM inbox_deliveries d WHERE state = 'pending'
		AND NOT EXISTS (SELECT 1 FROM inbox_rule_state s WHERE s.rule_id = d.rule_id AND s.paused_at IS NOT NULL)`).Scan(&at)
	if err != nil || at == nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// InboxPausedRules is how many rules are paused.
func (d *Store) InboxPausedRules(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRow(ctx, `SELECT count(*) FROM inbox_rule_state WHERE paused_at IS NOT NULL`).Scan(&n)
	return n, err
}

// InboxDeliveriesOf are the rows of the items ids, every version of them.
func (d *Store) InboxDeliveriesOf(ctx context.Context, ids []string) ([]InboxDelivery, error) {
	return d.inboxDeliveries(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
		WHERE item_id IN (SELECT value FROM json_each($1))`, ids)
}

// InboxRuleDeliveries are a rule's latest rows, newest first.
func (d *Store) InboxRuleDeliveries(ctx context.Context, ruleID string, limit int) ([]InboxDelivery, error) {
	return d.inboxDeliveries(ctx, `SELECT `+inboxDeliveryColumns+` FROM inbox_deliveries
		WHERE rule_id = $1 ORDER BY created_at DESC LIMIT $2`, ruleID, limit)
}

func (d *Store) inboxDeliveries(ctx context.Context, query string, args ...any) ([]InboxDelivery, error) {
	rows, err := d.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, scanInboxDelivery)
}

func scanInboxDelivery(row db.CollectableRow) (InboxDelivery, error) {
	var r InboxDelivery
	err := row.Scan(&r.RuleID, &r.ItemID, &r.Version, &r.Source, &r.AdapterID, &r.BatchKey, &r.Trust, &r.State,
		&r.RunID, &r.NotBefore, &r.LeaseUntil, &r.Attempts, &r.Reason, &r.Outcome, &r.OutcomeRef, &r.Error,
		&r.StartedAt, &r.FinishedAt, &r.CreatedAt, &r.UpdatedAt, &r.RuleDigest, &r.OmittedCount)
	return r, err
}

// PurgeInboxDeliveries deletes the delivered and skipped rows made before settledBefore and the failed and uncertain
// ones made before attentionBefore; a row still owed something stays.
func (d *Store) PurgeInboxDeliveries(ctx context.Context, settledBefore, attentionBefore time.Time) (int64, error) {
	var n int64
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM inbox_run_attempts WHERE started_at < $1`, settledBefore.Add(-time.Hour)); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM inbox_deliveries WHERE created_at < $1
		AND (state IN ('delivered', 'skipped') OR state IN ('failed', 'uncertain') AND created_at < $2)`,
			settledBefore, attentionBefore)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// InboxAgent returns the session holding a rule's reuse key on the selected computer.
func (d *Store) InboxAgent(ctx context.Context, machine, key string) (string, error) {
	var id string
	err := d.QueryRow(ctx, "SELECT session_id FROM inbox_agents WHERE machine_id=$1 AND reuse_key=$2", machine, key).Scan(&id)
	if errors.Is(err, db.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// BindInboxAgent gives a freshly started worker its permanent scope before the first input.
func (d *Store) BindInboxAgent(ctx context.Context, machine, session, role, key string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if key != "" {
			if _, err := tx.Exec(ctx, "UPDATE inbox_agents SET reuse_key=NULL WHERE reuse_key=$1", key); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "INSERT INTO inbox_agents (machine_id,session_id,role,reuse_key) VALUES ($1,$2,$3,NULLIF($4,''))", machine, session, role, key)
		return err
	})
}

// AddressInboxBatch records which versions the worker can inspect as soon as the send arrives.
func (d *Store) AddressInboxBatch(ctx context.Context, run, ref string, ids []string) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	result, err := d.Exec(ctx, `UPDATE inbox_deliveries SET outcome_ref=$1 WHERE run_id=$2 AND state='running'
		AND (outcome_ref='' OR outcome_ref=$1) AND item_id IN (SELECT value FROM json_each($3))`, ref, run, json.RawMessage(raw))
	if err == nil && result.RowsAffected() != int64(len(ids)) {
		return errors.New("inbox run no longer owns the batch")
	}
	return err
}
