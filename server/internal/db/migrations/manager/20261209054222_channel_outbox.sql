CREATE TABLE IF NOT EXISTS channel_adapters (
    adapter_id TEXT PRIMARY KEY,
    kind TEXT NOT NULL DEFAULT '',
    transport TEXT NOT NULL DEFAULT 'pull',
    descriptor_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(descriptor_json) AND json_type(descriptor_json) = 'object'),
    policy_tags_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(policy_tags_json) AND json_type(policy_tags_json) = 'array'),
    status TEXT NOT NULL DEFAULT 'online',
    last_heartbeat_at TEXT,
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE TABLE IF NOT EXISTS channel_threads (
    thread_key TEXT PRIMARY KEY,
    adapter_id TEXT NOT NULL,
    account_id TEXT NOT NULL DEFAULT '',
    conversation_id TEXT NOT NULL,
    thread_id TEXT NOT NULL DEFAULT '',
    display_name TEXT NOT NULL DEFAULT '',
    audience TEXT NOT NULL DEFAULT '',
    active_session_machine TEXT NOT NULL DEFAULT '',
    active_session_id TEXT NOT NULL DEFAULT '',
    reply_owner_session_id TEXT NOT NULL DEFAULT '',
    reply_hold_until TEXT,
    todo_id TEXT NOT NULL DEFAULT '',
    last_inbound_id TEXT NOT NULL DEFAULT '',
    last_outbox_id TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE INDEX IF NOT EXISTS channel_threads_adapter ON channel_threads (adapter_id, updated_at);

CREATE TABLE IF NOT EXISTS channel_outbox_messages (
    id TEXT PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    epoch INTEGER NOT NULL DEFAULT 1,
    adapter_id TEXT NOT NULL,
    account_id TEXT NOT NULL DEFAULT '',
    thread_key TEXT NOT NULL,
    target_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(target_json) AND json_type(target_json) = 'object'),
    content_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(content_json) AND json_type(content_json) = 'object'),
    edited_from_json TEXT NOT NULL DEFAULT '' CHECK (edited_from_json = '' OR json_valid(edited_from_json)),
    content_sha256 TEXT NOT NULL DEFAULT '',
    origin_kind TEXT NOT NULL DEFAULT '',
    machine_id TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    todo_id TEXT NOT NULL DEFAULT '',
    in_reply_to_inbox_id TEXT NOT NULL DEFAULT '',
    context_note TEXT NOT NULL DEFAULT '',
    hold_replies INTEGER NOT NULL DEFAULT 0 CHECK (hold_replies IN (0, 1)),
    hold_ttl_seconds INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL CHECK (status IN ('draft', 'pending_approval', 'queued', 'sending', 'sent', 'failed',
        'in_doubt', 'cancelled', 'recalled', 'expired')),
    policy_decision TEXT NOT NULL DEFAULT '',
    policy_rule_id TEXT NOT NULL DEFAULT '',
    interaction_id TEXT NOT NULL DEFAULT '',
    deliver_after TEXT,
    expires_at TEXT,
    lease_id TEXT NOT NULL DEFAULT '',
    lease_expires_at TEXT,
    attempt INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    next_attempt_at TEXT,
    external_message_id TEXT NOT NULL DEFAULT '',
    external_thread_id TEXT NOT NULL DEFAULT '',
    sent_at TEXT,
    recallable INTEGER NOT NULL DEFAULT 0 CHECK (recallable IN (0, 1)),
    recall_requested_at TEXT,
    recalled_at TEXT,
    last_error_code TEXT NOT NULL DEFAULT '',
    last_error_text TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE INDEX IF NOT EXISTS channel_outbox_dispatch ON channel_outbox_messages (adapter_id, status, next_attempt_at);
CREATE INDEX IF NOT EXISTS channel_outbox_external ON channel_outbox_messages (adapter_id, external_message_id)
    WHERE external_message_id <> '';
CREATE INDEX IF NOT EXISTS channel_outbox_thread ON channel_outbox_messages (thread_key, created_at);
CREATE INDEX IF NOT EXISTS channel_outbox_recent ON channel_outbox_messages (updated_at);
CREATE INDEX IF NOT EXISTS channel_outbox_rule ON channel_outbox_messages (policy_rule_id, created_at)
    WHERE policy_rule_id <> '';

CREATE TABLE IF NOT EXISTS channel_outbox_attempts (
    outbox_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    operation TEXT NOT NULL DEFAULT 'send' CHECK (operation IN ('send', 'recall')),
    lease_id TEXT NOT NULL,
    started_at TEXT NOT NULL,
    finished_at TEXT,
    outcome TEXT NOT NULL DEFAULT '',
    error_code TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (outbox_id, attempt, operation)
) STRICT;
