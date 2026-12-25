CREATE TABLE IF NOT EXISTS external_decisions (
    id TEXT PRIMARY KEY,
    source TEXT NOT NULL,
    dedupe_key TEXT NOT NULL,
    state_hash TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'snoozed', 'executing', 'completed', 'rejected', 'cancelled',
        'failed', 'dismissed', 'withdrawn')),
    epoch INTEGER NOT NULL DEFAULT 1,
    card_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(card_json) AND json_type(card_json) = 'object'),
    payload_json TEXT NOT NULL DEFAULT '' CHECK (payload_json = '' OR json_valid(payload_json)),
    todo_id TEXT NOT NULL DEFAULT '',
    external_ref TEXT NOT NULL DEFAULT '',
    resume_policy TEXT NOT NULL DEFAULT 'auto',
    inbox_item_id TEXT NOT NULL DEFAULT '',
    reopen_on_change INTEGER NOT NULL DEFAULT 0 CHECK (reopen_on_change IN (0, 1)),
    action_id TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    snooze_until TEXT,
    resolved_at TEXT,
    dispatch_status TEXT NOT NULL DEFAULT '',
    dispatched_at TEXT,
    outcome_summary TEXT NOT NULL DEFAULT '',
    evidence_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(evidence_json) AND json_type(evidence_json) = 'array'),
    closed_at TEXT,
    withdraw_resolution TEXT NOT NULL DEFAULT '',
    resume_status TEXT NOT NULL DEFAULT '',
    resume_delivery_id TEXT NOT NULL DEFAULT '',
    resume_target TEXT NOT NULL DEFAULT '',
    resumed_at TEXT,
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now()),
    UNIQUE (source, dedupe_key)
) STRICT;

CREATE INDEX IF NOT EXISTS external_decisions_recent ON external_decisions (state, updated_at);
CREATE INDEX IF NOT EXISTS external_decisions_ref ON external_decisions (external_ref, updated_at)
    WHERE external_ref <> '';
CREATE INDEX IF NOT EXISTS external_decisions_due ON external_decisions (updated_at)
    WHERE dispatch_status = 'pending' OR resume_status = 'pending';
