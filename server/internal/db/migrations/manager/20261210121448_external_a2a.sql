CREATE TABLE IF NOT EXISTS a2a_peers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    endpoint_url TEXT NOT NULL,
    card_url TEXT NOT NULL DEFAULT '',
    capabilities_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(capabilities_json) AND json_type(capabilities_json) = 'array'),
    auth_token_sealed TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    max_per_hour INTEGER NOT NULL DEFAULT 0,
    card_checked_at TEXT,
    card_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE TABLE IF NOT EXISTS external_a2a_tasks (
    id TEXT PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    epoch INTEGER NOT NULL DEFAULT 1,
    peer_id TEXT NOT NULL,
    intent TEXT NOT NULL,
    instruction TEXT NOT NULL DEFAULT '',
    input_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(input_json) AND json_type(input_json) = 'object'),
    constraints_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(constraints_json) AND json_type(constraints_json) = 'object'),
    request_sha256 TEXT NOT NULL DEFAULT '',
    callback_kind TEXT NOT NULL DEFAULT '',
    callback_id TEXT NOT NULL DEFAULT '',
    origin_kind TEXT NOT NULL DEFAULT '',
    machine_id TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'needs_input', 'completed', 'failed', 'cancelled',
        'blocked_dlp')),
    external_task_id TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    output_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(output_json) AND json_type(output_json) = 'object'),
    error TEXT NOT NULL DEFAULT '',
    policy_rule TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT,
    routed_epoch INTEGER NOT NULL DEFAULT 0,
    route_target TEXT NOT NULL DEFAULT '',
    routed_at TEXT,
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now()),
    finished_at TEXT
) STRICT;

CREATE INDEX IF NOT EXISTS external_a2a_tasks_peer ON external_a2a_tasks (peer_id, created_at);
CREATE INDEX IF NOT EXISTS external_a2a_tasks_due ON external_a2a_tasks (state, next_attempt_at);
CREATE INDEX IF NOT EXISTS external_a2a_tasks_updated ON external_a2a_tasks (updated_at, id);

CREATE TABLE IF NOT EXISTS external_a2a_events (
    task_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    source TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    http_status INTEGER NOT NULL DEFAULT 0,
    at TEXT NOT NULL,
    PRIMARY KEY (task_id, seq)
) STRICT;

CREATE UNIQUE INDEX IF NOT EXISTS external_a2a_events_key ON external_a2a_events (task_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE TABLE IF NOT EXISTS inbox_triage (
    item_id TEXT PRIMARY KEY,
    state TEXT NOT NULL CHECK (state IN ('open', 'handled', 'archived')),
    triage_note TEXT NOT NULL DEFAULT '',
    handled_by TEXT NOT NULL DEFAULT '',
    handled_at TEXT,
    linked_a2a_task_id TEXT NOT NULL DEFAULT '',
    linked_todo_id TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
) STRICT;
