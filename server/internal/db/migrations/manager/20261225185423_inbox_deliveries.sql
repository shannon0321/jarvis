-- The Inbox's delivery ledger: one row per rule (a builtin one or the owner's) and item version it handles, written
-- in the item's own transaction, and the rules paused by their breaker or by the owner.
CREATE TABLE IF NOT EXISTS inbox_deliveries (
    rule_id       TEXT NOT NULL,
    item_id       TEXT NOT NULL,
    version       TEXT NOT NULL,             -- the item's version: sha256(id || NUL || last)[:8 hex]
    source        TEXT NOT NULL DEFAULT '',  -- a connector's id, or "http:<source>" for a push
    adapter_id    TEXT NOT NULL DEFAULT '',  -- the adapter a push was verified to speak for
    batch_key     TEXT NOT NULL,             -- namespaced coalescing key
    trust         TEXT NOT NULL DEFAULT 'external_untrusted',
    state         TEXT NOT NULL CHECK (state IN ('pending','running','delivered','failed','uncertain','skipped')),
    run_id        TEXT NOT NULL DEFAULT '',  -- the dispatch key of an attempt, kept across retries
    not_before    TEXT NOT NULL,             -- UTC
    lease_until   TEXT,                      -- UTC, while running
    attempts      INTEGER NOT NULL DEFAULT 0,
    reason        TEXT NOT NULL DEFAULT '',  -- gate_archived|gate_retiered|quota|superseded|filed|rule_removed|backlog|batch_cap
    outcome       TEXT NOT NULL DEFAULT '',  -- one sentence for the owner
    outcome_ref   TEXT NOT NULL DEFAULT '',  -- session:<machine>/<session> | todo:<id> | decision:<id> | a2a:<id> | https://...
    error         TEXT NOT NULL DEFAULT '',
    started_at    TEXT,
    finished_at   TEXT,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    PRIMARY KEY (rule_id, item_id, version)
) STRICT;

CREATE INDEX IF NOT EXISTS inbox_deliveries_due     ON inbox_deliveries (state, not_before);
CREATE INDEX IF NOT EXISTS inbox_deliveries_item    ON inbox_deliveries (item_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS inbox_deliveries_rule    ON inbox_deliveries (rule_id, created_at DESC);
CREATE INDEX IF NOT EXISTS inbox_deliveries_created ON inbox_deliveries (created_at);
CREATE INDEX IF NOT EXISTS inbox_deliveries_run     ON inbox_deliveries (run_id) WHERE run_id <> '';

-- A paused rule: an overlay over its definition, never a change to it.
CREATE TABLE IF NOT EXISTS inbox_rule_state (
    rule_id       TEXT PRIMARY KEY,
    failures      INTEGER NOT NULL DEFAULT 0,
    paused_at     TEXT,
    paused_by     TEXT NOT NULL DEFAULT '',  -- 'breaker' | 'owner'
    paused_reason TEXT NOT NULL DEFAULT '',
    updated_at    TEXT NOT NULL
) STRICT;
