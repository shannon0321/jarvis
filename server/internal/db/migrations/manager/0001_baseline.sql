-- SQLite v1 baseline for the manager database.

CREATE TABLE a2a_messages (
    id TEXT NOT NULL,
    owner_key TEXT NOT NULL,
    request_id TEXT NOT NULL,
    target_machine TEXT NOT NULL,
    target_session TEXT NOT NULL,
    source_machine TEXT DEFAULT '' NOT NULL,
    source_session TEXT DEFAULT '' NOT NULL,
    state TEXT NOT NULL,
    revision INTEGER DEFAULT 1 NOT NULL,
    body TEXT NOT NULL CHECK (json_valid(body)),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    next_check TEXT,
    CONSTRAINT a2a_messages_owner_key_request_id_key UNIQUE (owner_key, request_id),
    CONSTRAINT a2a_messages_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE a2a_tasks (
    id TEXT NOT NULL,
    owner_key TEXT NOT NULL,
    request_id TEXT NOT NULL,
    target_machine TEXT NOT NULL,
    target_session TEXT NOT NULL,
    source_machine TEXT DEFAULT '' NOT NULL,
    source_session TEXT DEFAULT '' NOT NULL,
    context_id TEXT NOT NULL,
    state TEXT NOT NULL,
    revision INTEGER DEFAULT 1 NOT NULL,
    body TEXT NOT NULL CHECK (json_valid(body)),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    status_at TEXT DEFAULT (persona_now()) NOT NULL,
    next_check TEXT,
    CONSTRAINT a2a_tasks_owner_key_request_id_key UNIQUE (owner_key, request_id),
    CONSTRAINT a2a_tasks_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE agent_lifecycle_events (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    machine_id TEXT NOT NULL,
    session_id TEXT DEFAULT '' NOT NULL,
    incarnation TEXT DEFAULT '' NOT NULL,
    kind TEXT NOT NULL,
    occurred_at TEXT NOT NULL,
    received_at TEXT DEFAULT (persona_now()) NOT NULL,
    source TEXT NOT NULL,
    source_ref TEXT NOT NULL,
    turn_id TEXT DEFAULT '' NOT NULL,
    outcome TEXT DEFAULT '' NOT NULL,
    duration_ms INTEGER DEFAULT 0 NOT NULL,
    confidence TEXT NOT NULL,
    space_ref TEXT DEFAULT '' NOT NULL,
    todo_id TEXT DEFAULT '' NOT NULL,
    activity TEXT,
    CONSTRAINT agent_lifecycle_events_machine_id_session_id_incarnation_ki_key UNIQUE (machine_id, session_id, incarnation, kind, source, source_ref)
) STRICT;

CREATE TABLE agent_lifecycle_sources (
    machine_id TEXT NOT NULL,
    stream TEXT NOT NULL,
    ack INTEGER NOT NULL,
    CONSTRAINT agent_lifecycle_sources_ack_check CHECK ((ack >= 0)),
    CONSTRAINT agent_lifecycle_sources_pkey PRIMARY KEY (machine_id)
) STRICT;

CREATE TABLE agent_share_creations (
    actor TEXT NOT NULL,
    request_id TEXT NOT NULL,
    digest TEXT NOT NULL,
    share_id TEXT NOT NULL,
    CONSTRAINT agent_share_creations_pkey PRIMARY KEY (actor, request_id),
    CONSTRAINT agent_share_creations_share_id_fkey FOREIGN KEY (share_id) REFERENCES agent_shares(id)
) STRICT;

CREATE TABLE agent_share_objects (
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    actor TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    body TEXT NOT NULL CHECK (json_valid(body)),
    CONSTRAINT agent_share_objects_body_check CHECK ((octet_length(body) <= 33554432)),
    CONSTRAINT agent_share_objects_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE agent_shares (
    id TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    machine TEXT NOT NULL,
    session_id TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    live INTEGER NOT NULL CHECK (live IN (0, 1)),
    active INTEGER DEFAULT false NOT NULL CHECK (active IN (0, 1)),
    header TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(header)),
    body TEXT NOT NULL CHECK (json_valid(body)),
    last_ingested_at TEXT,
    CONSTRAINT agent_shares_body_check CHECK ((octet_length(body) <= 33554432)),
    CONSTRAINT agent_shares_header_check CHECK ((octet_length(header) <= 32768)),
    CONSTRAINT agent_shares_token_hash_check CHECK ((length(token_hash) = 64)),
    CONSTRAINT agent_shares_pkey PRIMARY KEY (id),
    CONSTRAINT agent_shares_token_hash_key UNIQUE (token_hash)
) STRICT;

CREATE TABLE assistant_always (
    session_id TEXT NOT NULL,
    key_hash TEXT NOT NULL,
    tool_name TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_always_pkey PRIMARY KEY (session_id, key_hash)
) STRICT;

CREATE TABLE assistant_captures (
    id TEXT NOT NULL,
    client_id TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    source TEXT DEFAULT '' NOT NULL,
    kind TEXT DEFAULT 'text' NOT NULL,
    text TEXT DEFAULT '' NOT NULL,
    url TEXT DEFAULT '' NOT NULL,
    space_hint TEXT DEFAULT '' NOT NULL,
    status TEXT DEFAULT 'new' NOT NULL,
    sort TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(sort)),
    filed_to TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(filed_to)),
    attempts INTEGER DEFAULT 0 NOT NULL,
    error TEXT DEFAULT '' NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_captures_client_id_key UNIQUE (client_id),
    CONSTRAINT assistant_captures_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE assistant_conversation_spaces (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    space TEXT NOT NULL,
    noted_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_conversation_spaces_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE assistant_entries (
    id TEXT NOT NULL,
    at TEXT NOT NULL,
    supersedes TEXT,
    body TEXT NOT NULL CHECK (json_valid(body)),
    CONSTRAINT assistant_entries_body_check CHECK ((json_type(body) = 'object')),
    CONSTRAINT assistant_entries_body_check1 CHECK (((body ->> 'type') IN ('fact', 'preference', 'rule', 'decision'))),
    CONSTRAINT assistant_entries_body_check2 CHECK (((body ->> 'by') IN ('user', 'agent', 'enkeep', 'import'))),
    CONSTRAINT assistant_entries_body_check3 CHECK (((body ->> 'trust') IN ('user_verbatim', 'user_relayed', 'repo', 'agent', 'inferred'))),
    CONSTRAINT assistant_entries_body_check4 CHECK (((body ->> 'status') IN ('active', 'superseded', 'wrong'))),
    CONSTRAINT assistant_entries_check CHECK (((body ->> 'id') = id)),
    CONSTRAINT assistant_entries_check1 CHECK ((supersedes IS DISTINCT FROM id)),
    CONSTRAINT assistant_entries_pkey PRIMARY KEY (id),
    CONSTRAINT assistant_entries_supersedes_fkey FOREIGN KEY (supersedes) REFERENCES assistant_entries(id)
) STRICT;

CREATE TABLE assistant_extension_grants (
    extension_id TEXT NOT NULL,
    category TEXT NOT NULL,
    granted_at TEXT DEFAULT (persona_now()) NOT NULL,
    granted_by TEXT NOT NULL,
    CONSTRAINT assistant_extension_grants_pkey PRIMARY KEY (extension_id, category)
) STRICT;

CREATE TABLE assistant_extension_trust (
    extension_id TEXT NOT NULL,
    trust TEXT NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_extension_trust_pkey PRIMARY KEY (extension_id)
) STRICT;

CREATE TABLE assistant_feed (
    id TEXT NOT NULL,
    conversation TEXT NOT NULL,
    at TEXT NOT NULL,
    kind TEXT NOT NULL,
    ref TEXT DEFAULT '' NOT NULL,
    body TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(body)),
    sent_at TEXT,
    updated_at TEXT,
    after_seq INTEGER,
    CONSTRAINT assistant_feed_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE assistant_info_categories (
    kind TEXT NOT NULL,
    ref TEXT NOT NULL,
    category TEXT NOT NULL,
    by TEXT NOT NULL,
    model TEXT DEFAULT '' NOT NULL,
    removed_by_user INTEGER DEFAULT false NOT NULL CHECK (removed_by_user IN (0, 1)),
    tagged_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_info_categories_pkey PRIMARY KEY (kind, ref, category)
) STRICT;

CREATE TABLE assistant_outside_directions (
    direction_id TEXT NOT NULL,
    machine_id TEXT DEFAULT '' NOT NULL,
    session_id TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_outside_directions_check CHECK (((machine_id = '') = (session_id = ''))),
    CONSTRAINT assistant_outside_directions_pkey PRIMARY KEY (direction_id)
) STRICT;

CREATE TABLE assistant_search_cursors (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    history TEXT DEFAULT '' NOT NULL,
    after_seq INTEGER DEFAULT 0 NOT NULL,
    indexed_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_search_cursors_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE assistant_search_items (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    item_id TEXT NOT NULL,
    role TEXT NOT NULL,
    ts TEXT,
    body TEXT NOT NULL,
    folded TEXT NOT NULL,
    CONSTRAINT assistant_search_items_pkey PRIMARY KEY (machine_id, session_id, seq, item_id)
) STRICT;

CREATE TABLE assistant_space_recordings (
    id TEXT NOT NULL,
    slug TEXT NOT NULL,
    file_name TEXT NOT NULL,
    revision INTEGER NOT NULL,
    started_at TEXT NOT NULL,
    complete INTEGER DEFAULT false NOT NULL CHECK (complete IN (0, 1)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    deleted_at TEXT,
    file_removed INTEGER DEFAULT false NOT NULL CHECK (file_removed IN (0, 1)),
    CONSTRAINT assistant_space_recordings_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE assistant_track_kinds (
    slug TEXT NOT NULL,
    title TEXT DEFAULT '' NOT NULL,
    config TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(config)),
    builtin INTEGER DEFAULT false NOT NULL CHECK (builtin IN (0, 1)),
    revision INTEGER DEFAULT 1 NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT assistant_track_kinds_slug_check CHECK ((length(slug) BETWEEN 2 AND 32 AND slug GLOB '[a-z]*' AND slug NOT GLOB '*[^a-z0-9-]*')),
    CONSTRAINT assistant_track_kinds_pkey PRIMARY KEY (slug)
) STRICT;

CREATE TABLE assistant_tracks (
    slug TEXT NOT NULL,
    kind TEXT DEFAULT 'space' NOT NULL,
    title TEXT DEFAULT '' NOT NULL,
    icon TEXT DEFAULT '' NOT NULL,
    description TEXT DEFAULT '' NOT NULL,
    default_categories TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(default_categories) AND json_type(default_categories) = 'array'),
    template TEXT DEFAULT 'space' NOT NULL,
    config_override TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(config_override)),
    dir_name TEXT DEFAULT '' NOT NULL,
    machine_id TEXT DEFAULT '' NOT NULL,
    default_launcher TEXT DEFAULT '' NOT NULL,
    default_model TEXT DEFAULT '' NOT NULL,
    builtin INTEGER DEFAULT false NOT NULL CHECK (builtin IN (0, 1)),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    archived_at TEXT,
    revision INTEGER DEFAULT 1 NOT NULL,
    CONSTRAINT assistant_tracks_description_check CHECK ((length(description) <= 120)),
    CONSTRAINT assistant_tracks_slug_check CHECK ((length(slug) BETWEEN 2 AND 32 AND slug GLOB '[a-z]*' AND slug NOT GLOB '*[^a-z0-9-]*')),
    CONSTRAINT assistant_tracks_pkey PRIMARY KEY (slug)
) STRICT;

CREATE TABLE assistant_view_actions (
    conversation TEXT NOT NULL,
    key TEXT NOT NULL,
    action TEXT NOT NULL,
    page TEXT DEFAULT '' NOT NULL,
    "values" TEXT DEFAULT '{}' NOT NULL CHECK (json_valid("values")),
    client_msg_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    text TEXT NOT NULL,
    status TEXT DEFAULT 'pending' NOT NULL,
    error TEXT DEFAULT '' NOT NULL,
    revision INTEGER DEFAULT 1 NOT NULL,
    claimed_until TEXT,
    at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    version INTEGER DEFAULT 0 NOT NULL,
    kind TEXT DEFAULT 'action' NOT NULL,
    reply TEXT DEFAULT '' NOT NULL,
    CONSTRAINT assistant_view_actions_kind_check CHECK ((kind IN ('action', 'html'))),
    CONSTRAINT assistant_view_actions_reply_check CHECK ((length(reply) <= 2000)),
    CONSTRAINT assistant_view_actions_revision_check CHECK (((revision > 0) AND (revision <= 9007199254740991))),
    CONSTRAINT assistant_view_actions_status_check CHECK ((status IN ('pending', 'sent', 'failed'))),
    CONSTRAINT assistant_view_actions_version_check CHECK (((version >= 0) AND (version <= 9007199254740991))),
    CONSTRAINT assistant_view_actions_message_id_key UNIQUE (message_id),
    CONSTRAINT assistant_view_actions_pkey PRIMARY KEY (conversation, key)
) STRICT;

CREATE TABLE assistant_view_blocks (
    conversation TEXT NOT NULL,
    key TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    block_index INTEGER NOT NULL,
    view TEXT NOT NULL CHECK (json_valid(view)),
    created_at TEXT NOT NULL,
    CONSTRAINT assistant_view_blocks_block_index_check CHECK (((block_index >= 0) AND (block_index < 3))),
    CONSTRAINT assistant_view_blocks_view_check CHECK ((json_type(view) = 'object')),
    CONSTRAINT assistant_view_blocks_pkey PRIMARY KEY (conversation, key)
) STRICT;

CREATE TABLE assistant_view_error_marks (
    conversation TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    passed_at TEXT NOT NULL,
    CONSTRAINT assistant_view_error_marks_pkey PRIMARY KEY (conversation, machine_id)
) STRICT;

CREATE TABLE assistant_view_errors (
    conversation TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    errors TEXT NOT NULL CHECK (json_valid(errors)),
    reported INTEGER DEFAULT false NOT NULL CHECK (reported IN (0, 1)),
    created_at TEXT NOT NULL,
    CONSTRAINT assistant_view_errors_pkey PRIMARY KEY (conversation, machine_id, item_id)
) STRICT;

CREATE TABLE assistant_views (
    id TEXT NOT NULL,
    conversation TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    view TEXT NOT NULL CHECK (json_valid(view)),
    version INTEGER DEFAULT 1 NOT NULL,
    row_revision INTEGER DEFAULT 1 NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT assistant_views_version_check CHECK (((version > 0) AND (version <= 9007199254740991))),
    CONSTRAINT assistant_views_view_check CHECK ((json_type(view) = 'object')),
    CONSTRAINT assistant_views_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE connector_secrets (
    connector TEXT NOT NULL,
    sealed TEXT NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT connector_secrets_pkey PRIMARY KEY (connector)
) STRICT;

CREATE TABLE conversation_histories (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    history TEXT DEFAULT '' NOT NULL,
    revision INTEGER DEFAULT 0 NOT NULL,
    coverage TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(coverage)),
    tail_seq INTEGER,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    summary BLOB DEFAULT X'' NOT NULL,
    summary_known INTEGER DEFAULT false NOT NULL CHECK (summary_known IN (0, 1)),
    CONSTRAINT conversation_histories_summary_check CHECK ((octet_length(summary) <= 65536)),
    CONSTRAINT conversation_histories_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE conversation_inputs (
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    client_msg_id TEXT NOT NULL,
    "position" INTEGER PRIMARY KEY AUTOINCREMENT,
    epoch INTEGER NOT NULL,
    payload BLOB NOT NULL,
    payload_hash BLOB NOT NULL,
    state TEXT DEFAULT 'queued' NOT NULL,
    CONSTRAINT conversation_inputs_payload_check CHECK ((octet_length(payload) <= 1048576)),
    CONSTRAINT conversation_inputs_payload_hash_check CHECK ((octet_length(payload_hash) = 32)),
    CONSTRAINT conversation_inputs_state_check CHECK ((state IN ('queued', 'sending', 'accepted', 'in_doubt', 'rejected'))),
    CONSTRAINT conversation_inputs_pkey UNIQUE (logical_machine, logical_session, client_msg_id),
    CONSTRAINT conversation_inputs_logical_machine_logical_session_fkey FOREIGN KEY (logical_machine, logical_session) REFERENCES logical_conversations(machine_id, session_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE conversation_interaction_routes (
    interaction_id TEXT NOT NULL,
    pending INTEGER DEFAULT true NOT NULL CHECK (pending IN (0, 1)),
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    epoch INTEGER NOT NULL,
    CONSTRAINT conversation_interaction_routes_pkey PRIMARY KEY (interaction_id),
    CONSTRAINT conversation_interaction_rout_logical_machine_logical_sess_fkey FOREIGN KEY (logical_machine, logical_session) REFERENCES logical_conversations(machine_id, session_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE conversation_items (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    "position" INTEGER NOT NULL,
    payload BLOB NOT NULL,
    complete INTEGER NOT NULL CHECK (complete IN (0, 1)),
    source_bytes INTEGER NOT NULL,
    exchange_boundary INTEGER CHECK (exchange_boundary IN (0, 1)),
    CONSTRAINT conversation_items_item_id_check CHECK (((octet_length(item_id) >= 1) AND (octet_length(item_id) <= 512))),
    CONSTRAINT conversation_items_payload_check CHECK ((octet_length(payload) <= 65536)),
    CONSTRAINT conversation_items_position_check CHECK (("position" >= 0)),
    CONSTRAINT conversation_items_seq_check CHECK ((seq > 0)),
    CONSTRAINT conversation_items_source_bytes_check CHECK ((source_bytes >= 0)),
    CONSTRAINT conversation_items_pkey PRIMARY KEY (machine_id, session_id, item_id),
    CONSTRAINT conversation_items_machine_id_session_id_fkey FOREIGN KEY (machine_id, session_id) REFERENCES conversation_histories(machine_id, session_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE conversation_prepared_candidates (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    operation_id TEXT NOT NULL,
    CONSTRAINT conversation_prepared_candidates_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE conversation_segment_closures (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    CONSTRAINT conversation_segment_closures_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE conversation_segments (
    id TEXT NOT NULL,
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    ordinal INTEGER NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    engine TEXT NOT NULL,
    launcher TEXT DEFAULT '' NOT NULL,
    model TEXT DEFAULT '' NOT NULL,
    effort TEXT DEFAULT '' NOT NULL,
    permission_mode TEXT DEFAULT '' NOT NULL,
    source_history TEXT NOT NULL,
    source_revision INTEGER DEFAULT 0 NOT NULL,
    seq_offset INTEGER NOT NULL,
    frozen_end INTEGER,
    state TEXT NOT NULL,
    close_pending INTEGER DEFAULT false NOT NULL CHECK (close_pending IN (0, 1)),
    CONSTRAINT conversation_segments_check CHECK (((frozen_end >= 0) AND (frozen_end <= (2147483646 - seq_offset)))),
    CONSTRAINT conversation_segments_engine_check CHECK ((engine <> '')),
    CONSTRAINT conversation_segments_ordinal_check CHECK ((ordinal > 0)),
    CONSTRAINT conversation_segments_seq_offset_check CHECK (((seq_offset >= 0) AND (seq_offset <= 2147483646))),
    CONSTRAINT conversation_segments_state_check CHECK ((state IN ('prepared', 'active', 'retired', 'abandoned'))),
    CONSTRAINT conversation_segments_logical_machine_logical_session_ordin_key UNIQUE (logical_machine, logical_session, ordinal),
    CONSTRAINT conversation_segments_machine_id_session_id_key UNIQUE (machine_id, session_id),
    CONSTRAINT conversation_segments_pkey PRIMARY KEY (id),
    CONSTRAINT conversation_segments_logical_machine_logical_session_fkey FOREIGN KEY (logical_machine, logical_session) REFERENCES logical_conversations(machine_id, session_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE conversation_switches (
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    operation_id TEXT NOT NULL,
    expected_epoch INTEGER NOT NULL,
    source_segment TEXT NOT NULL,
    target_segment TEXT,
    request BLOB NOT NULL,
    phase TEXT NOT NULL,
    error TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    handoff BLOB,
    start_claimed INTEGER DEFAULT false NOT NULL CHECK (start_claimed IN (0, 1)),
    CONSTRAINT conversation_switches_handoff_check CHECK ((octet_length(handoff) <= 262144)),
    CONSTRAINT conversation_switches_phase_check CHECK ((phase IN ('preparing', 'prepared', 'active', 'accepted', 'rejected', 'in_doubt'))),
    CONSTRAINT conversation_switches_request_check CHECK ((octet_length(request) <= 65536)),
    CONSTRAINT conversation_switches_pkey PRIMARY KEY (logical_machine, logical_session, operation_id),
    CONSTRAINT conversation_switches_logical_machine_logical_session_fkey FOREIGN KEY (logical_machine, logical_session) REFERENCES logical_conversations(machine_id, session_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE deleted_request_gates (
    id TEXT NOT NULL,
    CONSTRAINT deleted_request_gates_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE extension_metrics (
    extension TEXT NOT NULL,
    bucket_start TEXT NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    CONSTRAINT extension_metrics_pkey PRIMARY KEY (extension, bucket_start)
) STRICT;

CREATE TABLE extension_storage_spaces (
    id TEXT NOT NULL,
    plugin TEXT,
    extension_key TEXT NOT NULL,
    installed_at TEXT,
    runtime TEXT DEFAULT '' NOT NULL,
    retained INTEGER DEFAULT false NOT NULL CHECK (retained IN (0, 1)),
    retired_at TEXT,
    restore_request TEXT DEFAULT '' NOT NULL,
    restore_fingerprint TEXT DEFAULT '' NOT NULL,
    revision INTEGER DEFAULT 0 NOT NULL,
    state TEXT NOT NULL CHECK (json_valid(state)),
    state_bytes INTEGER GENERATED ALWAYS AS (octet_length(state)) STORED,
    CONSTRAINT extension_storage_spaces_check CHECK (((plugin IS NULL) = (installed_at IS NULL))),
    CONSTRAINT extension_storage_spaces_id_check CHECK (((octet_length(id) >= 20) AND (octet_length(id) <= 80))),
    CONSTRAINT extension_storage_spaces_state_bytes_check CHECK ((state_bytes <= 12582912)),
    CONSTRAINT extension_storage_spaces_pkey PRIMARY KEY (id),
    CONSTRAINT extension_storage_spaces_plugin_fkey FOREIGN KEY (plugin) REFERENCES plugins(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE extension_tokens (
    hash TEXT NOT NULL,
    manager TEXT NOT NULL,
    extension TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    scopes TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(scopes) AND json_type(scopes) = 'array'),
    all_scopes INTEGER DEFAULT false NOT NULL CHECK (all_scopes IN (0, 1)),
    issued_at TEXT DEFAULT (persona_now()) NOT NULL,
    revoked_at TEXT,
    reason TEXT DEFAULT '' NOT NULL,
    CONSTRAINT extension_tokens_check CHECK (((revoked_at IS NULL) = (reason = ''))),
    CONSTRAINT extension_tokens_hash_check CHECK ((length(hash) = 64 AND hash NOT GLOB '*[^0-9a-f]*')),
    CONSTRAINT extension_tokens_pkey PRIMARY KEY (hash)
) STRICT;

CREATE TABLE held_operations (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    op_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT DEFAULT '' NOT NULL,
    call TEXT NOT NULL CHECK (json_valid(call)),
    lang TEXT DEFAULT '' NOT NULL,
    state TEXT DEFAULT 'waiting' NOT NULL,
    failure TEXT DEFAULT '' NOT NULL,
    error TEXT DEFAULT '' NOT NULL,
    sent_at TEXT DEFAULT (persona_now()) NOT NULL,
    held_at TEXT DEFAULT (persona_now()) NOT NULL,
    tried_at TEXT,
    attempts INTEGER DEFAULT 0 NOT NULL,
    CONSTRAINT held_operations_state_check CHECK ((state IN ('waiting', 'sending', 'failed'))),
    CONSTRAINT held_operations_kind_machine_id_session_id_op_id_key UNIQUE (kind, machine_id, session_id, op_id)
) STRICT;

CREATE TABLE inbox_items (
    id TEXT NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    updated_at TEXT NOT NULL,
    done_at TEXT,
    source TEXT GENERATED ALWAYS AS ((data ->> 'source')) STORED,
    CONSTRAINT inbox_items_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE interactions (
    id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT DEFAULT '' NOT NULL,
    kind TEXT NOT NULL,
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    status TEXT DEFAULT 'pending' NOT NULL,
    resolution TEXT CHECK (resolution IS NULL OR (json_valid(resolution))),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    resolved_at TEXT,
    user_notified_at TEXT,
    auto_authorized_at TEXT,
    authorization_id TEXT DEFAULT '' NOT NULL,
    todo_id TEXT DEFAULT '' NOT NULL,
    CONSTRAINT interactions_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE kb_entities (
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    importance TEXT DEFAULT '' NOT NULL,
    relevance INTEGER DEFAULT 0 NOT NULL,
    tags TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(tags) AND json_type(tags) = 'array'),
    one_line TEXT DEFAULT '' NOT NULL,
    updated_at TEXT,
    CONSTRAINT kb_entities_pkey PRIMARY KEY (kind, id)
) STRICT;

CREATE TABLE logical_conversations (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    epoch INTEGER DEFAULT 1 NOT NULL,
    history TEXT NOT NULL,
    projection_version INTEGER DEFAULT 0 NOT NULL,
    revision INTEGER DEFAULT 0 NOT NULL,
    deleted_at TEXT,
    CONSTRAINT logical_conversations_epoch_check CHECK ((epoch > 0)),
    CONSTRAINT logical_conversations_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE machine_metrics (
    machine_id TEXT NOT NULL,
    ts TEXT NOT NULL,
    step INTEGER NOT NULL,
    cpu REAL,
    load REAL,
    mem_used INTEGER NOT NULL,
    mem_total INTEGER NOT NULL,
    swap_used INTEGER NOT NULL,
    swap_total INTEGER NOT NULL,
    net_rx REAL,
    net_tx REAL,
    disk_used INTEGER NOT NULL,
    disk_total INTEGER NOT NULL,
    battery_percent REAL,
    temp_c REAL,
    CONSTRAINT machine_metrics_pkey PRIMARY KEY (machine_id, ts, step)
) STRICT;

CREATE TABLE machine_systems (
    machine_id TEXT NOT NULL,
    system TEXT NOT NULL CHECK (json_valid(system)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT machine_systems_pkey PRIMARY KEY (machine_id)
) STRICT;

CREATE TABLE machine_usage (
    machine_id TEXT NOT NULL,
    ts TEXT NOT NULL,
    step INTEGER NOT NULL,
    model TEXT NOT NULL,
    launcher TEXT DEFAULT '' NOT NULL,
    input INTEGER DEFAULT 0 NOT NULL,
    cache_write INTEGER DEFAULT 0 NOT NULL,
    cache_read INTEGER DEFAULT 0 NOT NULL,
    output INTEGER DEFAULT 0 NOT NULL,
    requests INTEGER DEFAULT 0 NOT NULL,
    agent TEXT DEFAULT '' NOT NULL,
    CONSTRAINT machine_usage_pkey PRIMARY KEY (machine_id, ts, step, model, launcher, agent)
) STRICT;

CREATE TABLE mail_accounts (
    id TEXT NOT NULL,
    email TEXT NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    password_enc TEXT DEFAULT '' NOT NULL,
    oauth_enc TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT mail_accounts_email_key UNIQUE (email),
    CONSTRAINT mail_accounts_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE manager_moved (
    direction TEXT NOT NULL,
    at TEXT DEFAULT (persona_now()) NOT NULL,
    peer TEXT DEFAULT '' NOT NULL,
    CONSTRAINT manager_moved_direction_check CHECK ((direction IN ('in', 'out'))),
    CONSTRAINT manager_moved_pkey PRIMARY KEY (direction)
) STRICT;

CREATE TABLE manager_outbox (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    body BLOB NOT NULL,
    created_at TEXT NOT NULL,
    CONSTRAINT manager_outbox_kind_check CHECK ((kind IN ('push', 'broadcast'))),
    CONSTRAINT manager_outbox_id_key UNIQUE (id)
) STRICT;

CREATE TABLE model_usage (
    day TEXT NOT NULL,
    purpose TEXT NOT NULL,
    route TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    calls INTEGER DEFAULT 0 NOT NULL,
    failures INTEGER DEFAULT 0 NOT NULL,
    input_tokens INTEGER DEFAULT 0 NOT NULL,
    output_tokens INTEGER DEFAULT 0 NOT NULL,
    cache_read_input_tokens INTEGER DEFAULT 0 NOT NULL,
    cache_creation_input_tokens INTEGER DEFAULT 0 NOT NULL,
    CONSTRAINT model_usage_pkey PRIMARY KEY (day, purpose, route, provider, model)
) STRICT;

CREATE TABLE node_sessions (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    pane TEXT DEFAULT '' NOT NULL,
    launcher TEXT DEFAULT '' NOT NULL,
    cwd TEXT DEFAULT '' NOT NULL,
    started_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    tasks TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(tasks) AND json_type(tasks) = 'array'),
    creation_id TEXT DEFAULT '' NOT NULL,
    incarnation TEXT DEFAULT '' NOT NULL,
    CONSTRAINT node_sessions_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE plugin_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    plugin TEXT NOT NULL,
    action TEXT NOT NULL,
    actor TEXT NOT NULL,
    detail TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(detail)),
    at TEXT DEFAULT (persona_now()) NOT NULL
) STRICT;

CREATE TABLE plugin_identities (
    name TEXT NOT NULL,
    plugin TEXT NOT NULL,
    CONSTRAINT plugin_identities_pkey PRIMARY KEY (name),
    CONSTRAINT plugin_identities_plugin_fkey FOREIGN KEY (plugin) REFERENCES plugins(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE plugin_markets (
    id TEXT NOT NULL,
    spec TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    token_sealed TEXT DEFAULT '' NOT NULL,
    index_json TEXT CHECK (index_json IS NULL OR (json_valid(index_json))),
    warnings TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(warnings)),
    error TEXT DEFAULT '' NOT NULL,
    fetched_at TEXT,
    added_at TEXT DEFAULT (persona_now()) NOT NULL,
    signing_key TEXT DEFAULT '' NOT NULL,
    signature TEXT CHECK (signature IS NULL OR (json_valid(signature))),
    CONSTRAINT plugin_markets_pkey PRIMARY KEY (id),
    CONSTRAINT plugin_markets_spec_key UNIQUE (spec)
) STRICT;

CREATE TABLE plugin_secrets (
    plugin TEXT NOT NULL,
    name TEXT NOT NULL,
    sealed TEXT NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT plugin_secrets_pkey PRIMARY KEY (plugin, name),
    CONSTRAINT plugin_secrets_plugin_fkey FOREIGN KEY (plugin) REFERENCES plugins(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE plugins (
    id TEXT NOT NULL,
    source TEXT NOT NULL,
    origin TEXT DEFAULT '' NOT NULL,
    version TEXT NOT NULL,
    previous_version TEXT DEFAULT '' NOT NULL,
    manifest TEXT NOT NULL CHECK (json_valid(manifest)),
    granted TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(granted)),
    granted_digest TEXT DEFAULT '' NOT NULL,
    enabled INTEGER DEFAULT true NOT NULL CHECK (enabled IN (0, 1)),
    config TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(config)),
    remote TEXT CHECK (remote IS NULL OR (json_valid(remote))),
    installed_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    disabled_contributions TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(disabled_contributions)),
    market_key TEXT DEFAULT '' NOT NULL,
    previous_origin TEXT DEFAULT '' NOT NULL,
    previous_market_key TEXT DEFAULT '' NOT NULL,
    public_id TEXT DEFAULT '' NOT NULL,
    previous_id TEXT DEFAULT '' NOT NULL,
    pack_off TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(pack_off)),
    CONSTRAINT plugins_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE resource_leases (
    id TEXT NOT NULL,
    resource TEXT NOT NULL,
    seq INTEGER NOT NULL,
    state TEXT NOT NULL,
    dedupe_key TEXT NOT NULL,
    body TEXT NOT NULL CHECK (json_valid(body)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT resource_leases_state_check CHECK ((state IN ('queued', 'granted', 'released', 'expired', 'timeout', 'cancelled'))),
    CONSTRAINT resource_leases_pkey PRIMARY KEY (id),
    CONSTRAINT resource_leases_seq_key UNIQUE (seq)
) STRICT;

CREATE TABLE sealing_key (
    one INTEGER DEFAULT true NOT NULL CHECK (one IN (0, 1)),
    fingerprint TEXT NOT NULL,
    previous TEXT DEFAULT '' NOT NULL,
    rotated_at TEXT DEFAULT (persona_now()) NOT NULL,
    previous_dropped_at TEXT,
    CONSTRAINT sealing_key_one_check CHECK (one),
    CONSTRAINT sealing_key_pkey PRIMARY KEY (one)
) STRICT;

CREATE TABLE sent_as_user (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    at TEXT DEFAULT (persona_now()) NOT NULL,
    connector TEXT NOT NULL,
    action TEXT NOT NULL,
    target TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(target)),
    text TEXT DEFAULT '' NOT NULL,
    summary TEXT DEFAULT '' NOT NULL,
    origin TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(origin)),
    let_through TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(let_through)),
    message_ref TEXT DEFAULT '' NOT NULL,
    recalled_at TEXT
) STRICT;

CREATE TABLE IF NOT EXISTS sent_messages (
    client_msg_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    state TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    echo TEXT CHECK (echo IS NULL OR (json_valid(echo))),
    CONSTRAINT sent_messages_pkey PRIMARY KEY (client_msg_id)
) STRICT;

CREATE TABLE session_attribution_audit (
    id TEXT DEFAULT (persona_uuid()) NOT NULL,
    machine TEXT NOT NULL,
    session_id TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    administrator TEXT NOT NULL,
    reason TEXT NOT NULL,
    checkpoint_digest TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT session_attribution_audit_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE session_creation_intents (
    creation_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    issuer TEXT NOT NULL,
    owner_subject TEXT NOT NULL,
    assignment_generation TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT session_creation_intents_incarnation_key UNIQUE (incarnation),
    CONSTRAINT session_creation_intents_pkey PRIMARY KEY (creation_id)
) STRICT;

CREATE TABLE session_creation_receipts (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    creation_id TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    received_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT session_creation_receipts_machine_id_creation_id_key UNIQUE (machine_id, creation_id),
    CONSTRAINT session_creation_receipts_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE session_mode_changes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    from_mode TEXT DEFAULT '' NOT NULL,
    to_mode TEXT DEFAULT '' NOT NULL,
    applied TEXT DEFAULT '' NOT NULL,
    actor_kind TEXT DEFAULT '' NOT NULL,
    device_id TEXT DEFAULT '' NOT NULL,
    device_name TEXT DEFAULT '' NOT NULL,
    reason TEXT DEFAULT '' NOT NULL,
    at TEXT DEFAULT (persona_now()) NOT NULL
) STRICT;

CREATE TABLE session_share_ownership (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    issuer TEXT NOT NULL,
    owner_subject TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    assignment_generation TEXT NOT NULL,
    owner_revision INTEGER DEFAULT 1 NOT NULL,
    creation_id TEXT,
    audit_id TEXT DEFAULT (persona_uuid()) NOT NULL,
    attributed_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT session_share_ownership_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE session_views (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    seen_at TEXT DEFAULT (persona_now()) NOT NULL,
    completed_at TEXT,
    CONSTRAINT session_views_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE session_work (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    turn_at TEXT NOT NULL,
    work TEXT NOT NULL CHECK (json_valid(work)),
    wake_at TEXT,
    retries INTEGER DEFAULT 0 NOT NULL,
    wakes INTEGER DEFAULT 0 NOT NULL,
    interaction_id TEXT DEFAULT '' NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT session_work_pkey PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE TABLE session_work_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    at TEXT NOT NULL,
    machine_id TEXT DEFAULT '' NOT NULL,
    session_id TEXT DEFAULT '' NOT NULL,
    kind TEXT NOT NULL,
    detail TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(detail))
) STRICT;

CREATE TABLE settings (
    key TEXT NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT settings_pkey PRIMARY KEY (key)
) STRICT;

CREATE TABLE share_submission_receipts (
    submission_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    incarnation TEXT NOT NULL,
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    content_digest TEXT NOT NULL,
    sanitized_text TEXT NOT NULL,
    delivery_state TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT share_submission_receipts_delivery_state_check CHECK ((delivery_state IN ('pending', 'delivered', 'failed', 'unknown'))),
    CONSTRAINT share_submission_receipts_sanitized_text_check CHECK ((octet_length(sanitized_text) <= 32768)),
    CONSTRAINT share_submission_receipts_pkey UNIQUE (submission_id)
) STRICT;

CREATE TABLE subscription_items (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    subscription_id TEXT NOT NULL,
    uid TEXT NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    created_at TEXT NOT NULL,
    CONSTRAINT subscription_items_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE subscription_seen (
    subscription_id TEXT NOT NULL,
    uid TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    first_seen_at TEXT NOT NULL,
    CONSTRAINT subscription_seen_pkey PRIMARY KEY (subscription_id, uid),
    CONSTRAINT subscription_seen_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE subscriptions (
    id TEXT NOT NULL,
    connector TEXT NOT NULL,
    source TEXT NOT NULL,
    revision INTEGER NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    lease_until TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT subscriptions_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE supervision_decision_outbox (
    decision_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    supervisor TEXT NOT NULL,
    body TEXT NOT NULL,
    created_at TEXT NOT NULL,
    sent_at TEXT,
    stale_at TEXT,
    CONSTRAINT supervision_decision_outbox_pkey PRIMARY KEY (decision_id),
    CONSTRAINT supervision_decision_outbox_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE supervision_session_bindings (
    launch_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    binding TEXT NOT NULL CHECK (json_valid(binding)),
    CONSTRAINT supervision_session_bindings_pkey PRIMARY KEY (launch_id),
    CONSTRAINT supervision_session_bindings_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE task_brief_todos (
    todo_id TEXT NOT NULL,
    brief_id TEXT NOT NULL,
    continues TEXT DEFAULT '' NOT NULL,
    reason TEXT DEFAULT '' NOT NULL,
    linked_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT task_brief_todos_pkey PRIMARY KEY (todo_id),
    CONSTRAINT task_brief_todos_brief_id_fkey FOREIGN KEY (brief_id) REFERENCES task_briefs(id) ON DELETE CASCADE,
    CONSTRAINT task_brief_todos_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE task_briefs (
    id TEXT NOT NULL,
    brief TEXT NOT NULL CHECK (json_valid(brief)),
    state TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(state)),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT task_briefs_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE task_estimate_rounds (
    round_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    brief_id TEXT NOT NULL,
    plan_id TEXT NOT NULL,
    dispatched_at TEXT NOT NULL,
    kind TEXT NOT NULL,
    read_only INTEGER NOT NULL CHECK (read_only IN (0, 1)),
    role TEXT NOT NULL,
    tier TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    repository TEXT NOT NULL,
    admitted_at TEXT,
    session_id TEXT DEFAULT '' NOT NULL,
    completed_at TEXT,
    accepted_at TEXT,
    actual_minutes INTEGER,
    CONSTRAINT task_estimate_rounds_actual_minutes_check CHECK ((actual_minutes > 0)),
    CONSTRAINT task_estimate_rounds_check CHECK (((admitted_at IS NULL) = (session_id = ''))),
    CONSTRAINT task_estimate_rounds_check1 CHECK (((accepted_at IS NULL) = (completed_at IS NULL))),
    CONSTRAINT task_estimate_rounds_check2 CHECK (((accepted_at IS NULL) = (actual_minutes IS NULL))),
    CONSTRAINT task_estimate_rounds_pkey PRIMARY KEY (round_id),
    CONSTRAINT task_estimate_rounds_brief_id_fkey FOREIGN KEY (brief_id) REFERENCES task_briefs(id) ON DELETE CASCADE,
    CONSTRAINT task_estimate_rounds_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE task_plans (
    id TEXT NOT NULL,
    conversation TEXT NOT NULL,
    tasks TEXT NOT NULL CHECK (json_valid(tasks)),
    state TEXT DEFAULT 'open' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT task_plans_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE task_workspace_heads (
    todo_id TEXT NOT NULL,
    operation_id TEXT NOT NULL,
    CONSTRAINT task_workspace_heads_pkey PRIMARY KEY (todo_id),
    CONSTRAINT task_workspace_heads_operation_id_fkey FOREIGN KEY (operation_id) REFERENCES task_workspace_operations(operation_id),
    CONSTRAINT task_workspace_heads_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE task_workspace_operations (
    operation_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    record TEXT NOT NULL CHECK (json_valid(record)),
    CONSTRAINT task_workspace_operations_pkey PRIMARY KEY (operation_id),
    CONSTRAINT task_workspace_operations_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_agents (
    todo_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    linked_at TEXT DEFAULT (persona_now()) NOT NULL,
    released_at TEXT,
    title TEXT DEFAULT '' NOT NULL,
    cwd TEXT DEFAULT '' NOT NULL,
    agent TEXT DEFAULT '' NOT NULL,
    start_error TEXT DEFAULT '' NOT NULL,
    source TEXT DEFAULT 'manual' NOT NULL,
    via TEXT DEFAULT '' NOT NULL,
    dismissed_at TEXT,
    assignment TEXT CHECK (assignment IS NULL OR (json_valid(assignment))),
    CONSTRAINT todo_agents_pkey PRIMARY KEY (todo_id, machine_id, session_id),
    CONSTRAINT todo_agents_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_decisions (
    id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    question TEXT NOT NULL,
    choice TEXT NOT NULL,
    reason TEXT DEFAULT '' NOT NULL,
    source TEXT DEFAULT 'manual' NOT NULL,
    source_machine TEXT DEFAULT '' NOT NULL,
    source_session TEXT DEFAULT '' NOT NULL,
    source_message TEXT DEFAULT '' NOT NULL,
    supersedes_id TEXT,
    created_at TEXT NOT NULL,
    CONSTRAINT todo_decisions_pkey PRIMARY KEY (id),
    CONSTRAINT todo_decisions_supersedes_id_fkey FOREIGN KEY (supersedes_id) REFERENCES todo_decisions(id) ON DELETE SET NULL,
    CONSTRAINT todo_decisions_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_images (
    todo_id TEXT NOT NULL,
    id TEXT NOT NULL,
    "position" INTEGER NOT NULL,
    mime TEXT NOT NULL,
    width INTEGER NOT NULL,
    height INTEGER NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    data BLOB NOT NULL,
    CONSTRAINT todo_images_pkey PRIMARY KEY (todo_id, id),
    CONSTRAINT todo_images_todo_id_position_key UNIQUE (todo_id, "position"),
    CONSTRAINT todo_images_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_imports (
    source TEXT NOT NULL,
    external_id TEXT NOT NULL,
    todo_id TEXT,
    fingerprint TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT todo_imports_external_id_set CHECK ((external_id <> '')),
    CONSTRAINT todo_imports_source_known CHECK ((source = 'reminders')),
    CONSTRAINT todo_imports_pkey PRIMARY KEY (source, external_id),
    CONSTRAINT todo_imports_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE SET NULL
) STRICT;

CREATE TABLE todo_outcome_completions (
    todo_id TEXT NOT NULL,
    completion_key TEXT NOT NULL,
    CONSTRAINT todo_outcome_completions_pkey PRIMARY KEY (todo_id, completion_key),
    CONSTRAINT todo_outcome_completions_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_pr_followups (
    followup_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    pr_url TEXT NOT NULL,
    supervisor TEXT NOT NULL,
    origin TEXT DEFAULT '' NOT NULL,
    head_oid TEXT DEFAULT '' NOT NULL,
    state TEXT DEFAULT '' NOT NULL,
    review TEXT DEFAULT '' NOT NULL,
    changes_requested_at TEXT,
    last_observed_at TEXT,
    created_at TEXT NOT NULL,
    notified_conflict_head TEXT DEFAULT '' NOT NULL,
    notified_review_head TEXT DEFAULT '' NOT NULL,
    CONSTRAINT todo_pr_followups_pkey PRIMARY KEY (followup_id),
    CONSTRAINT todo_pr_followups_todo_id_pr_url_key UNIQUE (todo_id, pr_url),
    CONSTRAINT todo_pr_followups_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_repository_link_receipts (
    todo_id TEXT NOT NULL,
    seen_urls TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(seen_urls) AND json_type(seen_urls) = 'array'),
    legacy_imported INTEGER DEFAULT false NOT NULL CHECK (legacy_imported IN (0, 1)),
    CONSTRAINT todo_repository_link_receipts_pkey PRIMARY KEY (todo_id),
    CONSTRAINT todo_repository_link_receipts_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_repository_sets (
    todo_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    repositories TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(repositories)),
    CONSTRAINT todo_repository_sets_repositories_check CHECK ((json_type(repositories) = 'array')),
    CONSTRAINT todo_repository_sets_revision_check CHECK (((revision >= 0) AND (revision <= 9007199254740991))),
    CONSTRAINT todo_repository_sets_pkey PRIMARY KEY (todo_id),
    CONSTRAINT todo_repository_sets_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_spaces (
    todo_id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    space TEXT NOT NULL,
    linked_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT todo_spaces_pkey PRIMARY KEY (todo_id, machine_id, space),
    CONSTRAINT todo_spaces_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_supervision (
    todo_id TEXT NOT NULL,
    supervisor TEXT NOT NULL,
    done_when TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(done_when)),
    expect_minutes INTEGER DEFAULT 0 NOT NULL,
    state TEXT DEFAULT '' NOT NULL,
    round INTEGER DEFAULT 0 NOT NULL,
    reviews TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(reviews)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    auto_review TEXT CHECK (auto_review IS NULL OR (json_valid(auto_review))),
    criteria TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(criteria)),
    waits TEXT CHECK (waits IS NULL OR (json_valid(waits))),
    pending_since TEXT,
    cardless_told_at TEXT,
    supervisor_source TEXT DEFAULT '' NOT NULL,
    above TEXT DEFAULT '' NOT NULL,
    checks TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(checks)),
    revision INTEGER DEFAULT 0 NOT NULL,
    seen TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(seen)),
    on_done TEXT DEFAULT '' NOT NULL,
    owner_updates TEXT DEFAULT '' NOT NULL,
    escalation TEXT CHECK (escalation IS NULL OR (json_valid(escalation))),
    next_check_at TEXT,
    check_note TEXT DEFAULT '' NOT NULL,
    spec_rev INTEGER DEFAULT 0 NOT NULL,
    spec_updated_at TEXT,
    seen_spec_rev INTEGER DEFAULT 0 NOT NULL,
    runs TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(runs)),
    CONSTRAINT todo_supervision_pkey PRIMARY KEY (todo_id),
    CONSTRAINT todo_supervision_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todo_workspace_rules (
    todo_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    rules TEXT NOT NULL CHECK (json_valid(rules)),
    CONSTRAINT todo_workspace_rules_pkey PRIMARY KEY (todo_id),
    CONSTRAINT todo_workspace_rules_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE todos (
    id TEXT NOT NULL,
    title TEXT NOT NULL,
    notes TEXT DEFAULT '' NOT NULL,
    done_at TEXT,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    origin TEXT DEFAULT '' NOT NULL,
    plan_id TEXT DEFAULT '' NOT NULL,
    start_error TEXT DEFAULT '' NOT NULL,
    done_by TEXT DEFAULT '' NOT NULL,
    done_reason TEXT DEFAULT '' NOT NULL,
    reopened_at TEXT,
    quiet INTEGER DEFAULT false NOT NULL CHECK (quiet IN (0, 1)),
    thread TEXT CHECK (thread IS NULL OR (json_valid(thread))),
    source TEXT CHECK (source IS NULL OR (json_valid(source))),
    due_at TEXT,
    due_date TEXT,
    remind_at TEXT,
    reminded_at TEXT,
    priority TEXT DEFAULT '' NOT NULL,
    project TEXT DEFAULT '' NOT NULL,
    kind TEXT DEFAULT '' NOT NULL,
    seen_at TEXT,
    inbox_item TEXT DEFAULT '' NOT NULL,
    part_of TEXT DEFAULT '' NOT NULL,
    after_ids TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(after_ids) AND json_type(after_ids) = 'array'),
    restored_at TEXT,
    someday_until TEXT,
    require_accepted_after INTEGER DEFAULT false NOT NULL CHECK (require_accepted_after IN (0, 1)),
    responsible TEXT CHECK (responsible IS NULL OR (json_valid(responsible))),
    CONSTRAINT todos_due_one CHECK (((due_date IS NULL) OR (due_at IS NULL))),
    CONSTRAINT todos_priority_known CHECK ((priority IN ('', 'high', 'low'))),
    CONSTRAINT todos_responsible_valid CHECK (((responsible IS NULL) OR ((json_type(responsible) = 'object') AND (COALESCE(json_type(responsible, '$.kind'), '') = 'text') AND (COALESCE((responsible ->> 'kind'), '') IN ('session', 'person')) AND (COALESCE(json_type(responsible, '$.name'), '') = 'text') AND (length(trim(COALESCE((responsible ->> 'name'), ''))) > 0) AND ((NOT (json_type(responsible, '$.machine_id') IS NOT NULL)) OR (COALESCE(json_type(responsible, '$.machine_id'), '') = 'text')) AND ((NOT (json_type(responsible, '$.session_id') IS NOT NULL)) OR (COALESCE(json_type(responsible, '$.session_id'), '') = 'text'))))),
    CONSTRAINT todos_source_keys CHECK (((source IS NULL) OR ((json_type(source, '$.channel') IS NOT NULL) AND (json_type(source, '$.chat_id') IS NOT NULL) AND (json_type(source, '$.message_id') IS NOT NULL)))),
    CONSTRAINT todos_thread_keys CHECK (((thread IS NULL) OR ((json_type(thread, '$.channel') IS NOT NULL) AND (json_type(thread, '$.chat_id') IS NOT NULL) AND (json_type(thread, '$.thread_id') IS NOT NULL)))),
    CONSTRAINT todos_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE urgent_calls (
    id TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    conversation TEXT NOT NULL,
    matter TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT DEFAULT '' NOT NULL,
    why TEXT NOT NULL,
    rule_id TEXT DEFAULT '' NOT NULL,
    rule_text TEXT DEFAULT '' NOT NULL,
    happening TEXT DEFAULT '' NOT NULL,
    owner_quote TEXT DEFAULT '' NOT NULL,
    interaction_id TEXT DEFAULT '' NOT NULL,
    state TEXT NOT NULL,
    attempt INTEGER DEFAULT 1 NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    rang_at TEXT,
    next_at TEXT,
    step TEXT DEFAULT '' NOT NULL,
    reminders INTEGER DEFAULT 0 NOT NULL,
    answered_at TEXT,
    ended_at TEXT,
    seconds INTEGER DEFAULT 0 NOT NULL,
    outcome TEXT DEFAULT '' NOT NULL,
    transcript TEXT DEFAULT '' NOT NULL,
    version INTEGER DEFAULT 0 NOT NULL,
    CONSTRAINT urgent_calls_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE usage_backfill (
    machine_id TEXT NOT NULL,
    through TEXT,
    done_at TEXT,
    hours INTEGER DEFAULT 0 NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    agent TEXT DEFAULT '' NOT NULL,
    CONSTRAINT usage_backfill_pkey PRIMARY KEY (machine_id, agent)
) STRICT;

CREATE TABLE workspace_board (
    id INTEGER DEFAULT true NOT NULL CHECK (id IN (0, 1)),
    revision INTEGER DEFAULT 0 NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT workspace_board_data_check CHECK ((json_type(data) = 'object')),
    CONSTRAINT workspace_board_id_check CHECK (id),
    CONSTRAINT workspace_board_revision_check CHECK ((revision >= 0)),
    CONSTRAINT workspace_board_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE workspace_board_activity (
    revision INTEGER NOT NULL,
    board_id INTEGER DEFAULT true NOT NULL CHECK (board_id IN (0, 1)),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    change_count INTEGER NOT NULL,
    card_count INTEGER NOT NULL,
    kinds TEXT NOT NULL CHECK (json_valid(kinds) AND json_type(kinds) = 'array'),
    card_ids TEXT NOT NULL CHECK (json_valid(card_ids) AND json_type(card_ids) = 'array'),
    changes TEXT NOT NULL CHECK (json_valid(changes)),
    encoded_bytes INTEGER NOT NULL,
    CONSTRAINT workspace_board_activity_board_id_check CHECK (board_id),
    CONSTRAINT workspace_board_activity_card_count_check CHECK ((card_count >= 0)),
    CONSTRAINT workspace_board_activity_change_count_check CHECK ((change_count >= 0)),
    CONSTRAINT workspace_board_activity_changes_check CHECK ((json_type(changes) = 'array')),
    CONSTRAINT workspace_board_activity_encoded_bytes_check CHECK ((encoded_bytes >= 0)),
    CONSTRAINT workspace_board_activity_revision_check CHECK ((revision > 0)),
    CONSTRAINT workspace_board_activity_pkey PRIMARY KEY (revision),
    CONSTRAINT workspace_board_activity_board_id_fkey FOREIGN KEY (board_id) REFERENCES workspace_board(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE workspace_naming_plans (
    operation_id TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    plan TEXT NOT NULL CHECK (json_valid(plan)),
    CONSTRAINT workspace_naming_plans_pkey PRIMARY KEY (operation_id),
    CONSTRAINT workspace_naming_plans_todo_id_fkey FOREIGN KEY (todo_id) REFERENCES todos(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE workspace_snapshots (
    machine_id TEXT NOT NULL,
    data TEXT NOT NULL CHECK (json_valid(data)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT workspace_snapshots_pkey PRIMARY KEY (machine_id)
) STRICT;

CREATE INDEX a2a_messages_due ON a2a_messages (next_check) WHERE (next_check IS NOT NULL);

CREATE INDEX a2a_messages_sender ON a2a_messages (owner_key, target_machine, target_session, created_at);

CREATE UNIQUE INDEX a2a_tasks_active_target ON a2a_tasks (target_machine, target_session) WHERE (state IN ('submitted', 'working', 'input_required', 'auth_required'));

CREATE INDEX a2a_tasks_delivery ON a2a_tasks (next_check) WHERE (next_check IS NOT NULL);

CREATE INDEX a2a_tasks_owner ON a2a_tasks (owner_key, created_at DESC, id DESC);

CREATE INDEX a2a_tasks_target ON a2a_tasks (target_machine, target_session, created_at DESC, id DESC);

CREATE INDEX agent_lifecycle_retention ON agent_lifecycle_events (occurred_at);

CREATE INDEX agent_lifecycle_session ON agent_lifecycle_events (machine_id, session_id, revision DESC);

CREATE INDEX agent_lifecycle_todo ON agent_lifecycle_events (todo_id, revision DESC) WHERE (todo_id <> '');

CREATE INDEX agent_share_ingestion_queue ON agent_shares (last_ingested_at, id) WHERE live;

CREATE INDEX agent_share_objects_expiry ON agent_share_objects (expires_at);

CREATE INDEX agent_shares_live ON agent_shares (expires_at) WHERE live;

CREATE INDEX agent_shares_owner ON agent_shares (issuer, subject);

CREATE INDEX assistant_captures_status ON assistant_captures (status, created_at);

CREATE INDEX assistant_conversation_spaces_session ON assistant_conversation_spaces (session_id);

CREATE UNIQUE INDEX assistant_entries_successor ON assistant_entries (supersedes) WHERE (supersedes IS NOT NULL);

CREATE INDEX assistant_entries_time ON assistant_entries (at, id);

CREATE INDEX assistant_feed_conversation ON assistant_feed (conversation, at);

CREATE INDEX assistant_feed_dismissed_ref ON assistant_feed (ref) WHERE ((kind = 'message') AND (json_type(body, '$.dismissal_id') IS NOT NULL));

CREATE INDEX assistant_feed_sent ON assistant_feed (conversation, sent_at) WHERE (kind = 'message');

CREATE INDEX assistant_feed_unsent ON assistant_feed (kind, ref, at) WHERE json_type(body, '$.sent_at') IS NULL;

CREATE INDEX assistant_feed_updated ON assistant_feed (conversation, updated_at) WHERE ((kind = 'message') AND (updated_at IS NOT NULL));

CREATE INDEX assistant_space_recordings_started ON assistant_space_recordings (started_at);

CREATE INDEX assistant_view_actions_pending ON assistant_view_actions (updated_at) WHERE (status = 'pending');

CREATE INDEX assistant_views_conversation ON assistant_views (conversation, created_at, id);

CREATE INDEX conversation_inputs_queue ON conversation_inputs (logical_machine, logical_session, "position") WHERE (state = 'queued');

CREATE INDEX conversation_items_sequence ON conversation_items (machine_id, session_id, seq, "position", item_id);

CREATE UNIQUE INDEX conversation_one_active_segment ON conversation_segments (logical_machine, logical_session) WHERE (state = 'active');

CREATE UNIQUE INDEX conversation_one_unfinished_switch ON conversation_switches (logical_machine, logical_session) WHERE (phase IN ('preparing', 'prepared', 'active', 'in_doubt'));

CREATE INDEX extension_metrics_bucket_start ON extension_metrics (bucket_start);

CREATE UNIQUE INDEX extension_storage_active_plugin ON extension_storage_spaces (plugin) WHERE (plugin IS NOT NULL);

CREATE INDEX extension_storage_retained_key ON extension_storage_spaces (extension_key, retired_at) WHERE retained;

CREATE UNIQUE INDEX extension_tokens_live ON extension_tokens (manager, extension) WHERE (revoked_at IS NULL);

CREATE INDEX extension_tokens_revoked ON extension_tokens (manager, revoked_at) WHERE (revoked_at IS NOT NULL);

CREATE INDEX held_operations_machine ON held_operations (machine_id, seq);

CREATE INDEX inbox_items_open ON inbox_items (done_at, id);

CREATE INDEX inbox_items_source ON inbox_items (source);

CREATE INDEX interactions_auto_authorized ON interactions (auto_authorized_at) WHERE (auto_authorized_at IS NOT NULL);

CREATE INDEX interactions_created ON interactions (created_at DESC);

CREATE INDEX interactions_pending ON interactions (id) WHERE (status = 'pending');

CREATE INDEX interactions_session ON interactions (machine_id, session_id, created_at DESC);

CREATE INDEX interactions_user_notified ON interactions (user_notified_at) WHERE (user_notified_at IS NOT NULL);

CREATE INDEX kb_entities_rank ON kb_entities (kind, importance, relevance DESC);

CREATE INDEX machine_metrics_raw ON machine_metrics (ts) WHERE (step = 10);

CREATE INDEX machine_usage_minutes ON machine_usage (ts) WHERE (step = 60);

CREATE INDEX machine_usage_ts ON machine_usage (ts);

CREATE INDEX node_sessions_started ON node_sessions (machine_id, started_at);

CREATE INDEX plugin_audit_at ON plugin_audit (at DESC, id DESC);

CREATE INDEX plugin_audit_plugin ON plugin_audit (plugin, at);

CREATE INDEX plugin_identities_plugin ON plugin_identities (plugin);

CREATE UNIQUE INDEX plugins_public_id ON plugins (public_id) WHERE (public_id <> '');

CREATE UNIQUE INDEX resource_leases_active_key ON resource_leases (resource, dedupe_key) WHERE (state IN ('queued', 'granted'));

CREATE INDEX resource_leases_queue ON resource_leases (resource, seq);

CREATE INDEX sent_as_user_at ON sent_as_user (at);

CREATE INDEX sent_as_user_connector_at ON sent_as_user (connector, at);

CREATE INDEX IF NOT EXISTS sent_messages_created ON sent_messages (created_at);

CREATE INDEX IF NOT EXISTS sent_messages_machine_echo_created ON sent_messages (machine_id, created_at) WHERE (echo IS NOT NULL);

CREATE INDEX session_mode_changes_session ON session_mode_changes (machine_id, session_id, at);

CREATE INDEX session_views_seen ON session_views (seen_at);

CREATE INDEX session_work_events_at ON session_work_events (at);

CREATE INDEX share_submission_session_sequence ON share_submission_receipts (machine_id, session_id, incarnation, sequence);

CREATE INDEX subscription_items_of ON subscription_items (subscription_id, seq);

CREATE INDEX subscription_seen_age ON subscription_seen (subscription_id, first_seen_at DESC);

CREATE INDEX subscriptions_connector ON subscriptions (connector);

CREATE INDEX supervision_decision_outbox_pending_idx ON supervision_decision_outbox (created_at, decision_id) WHERE ((sent_at IS NULL) AND (stale_at IS NULL));

CREATE INDEX supervision_session_bindings_pending ON supervision_session_bindings (todo_id, launch_id) WHERE ((binding ->> 'state') IN ('prepared', 'ready'));

CREATE INDEX task_brief_todos_brief ON task_brief_todos (brief_id, linked_at);

CREATE INDEX task_estimate_rounds_pending ON task_estimate_rounds (kind, read_only, role, tier) WHERE ((accepted_at IS NULL) AND (admitted_at IS NOT NULL));

CREATE INDEX task_estimate_rounds_samples ON task_estimate_rounds (kind, read_only, role, tier, accepted_at DESC, round_id DESC) WHERE (accepted_at IS NOT NULL);

CREATE INDEX task_plans_conversation ON task_plans (conversation, created_at);

CREATE INDEX task_workspace_operations_todo ON task_workspace_operations (todo_id);

CREATE UNIQUE INDEX todo_agents_active ON todo_agents (machine_id, session_id) WHERE (released_at IS NULL);

CREATE INDEX todo_agents_machine_session_linked ON todo_agents (machine_id, session_id, linked_at DESC);

CREATE INDEX todo_agents_todo ON todo_agents (todo_id);

CREATE UNIQUE INDEX todo_decisions_card ON todo_decisions (todo_id, source_message, question) WHERE (source_message <> '');

CREATE INDEX todo_decisions_supersedes ON todo_decisions (supersedes_id) WHERE (supersedes_id IS NOT NULL);

CREATE INDEX todo_decisions_todo ON todo_decisions (todo_id, created_at);

CREATE UNIQUE INDEX todo_imports_todo ON todo_imports (todo_id) WHERE (todo_id IS NOT NULL);

CREATE INDEX todo_pr_followups_active ON todo_pr_followups (last_observed_at);

CREATE INDEX todo_spaces_todo ON todo_spaces (todo_id);

CREATE UNIQUE INDEX todo_spaces_unique_space ON todo_spaces (machine_id, space);

CREATE INDEX todos_created ON todos (created_at DESC);

CREATE INDEX todos_origin ON todos (origin) WHERE (origin <> '');

CREATE UNIQUE INDEX todos_thread ON todos (((thread ->> 'channel')), ((thread ->> 'chat_id')), ((thread ->> 'thread_id'))) WHERE (thread IS NOT NULL);

CREATE INDEX urgent_calls_created_at ON urgent_calls (created_at);

CREATE INDEX urgent_calls_next_at ON urgent_calls (next_at) WHERE (next_at IS NOT NULL);

CREATE INDEX workspace_naming_plans_todo ON workspace_naming_plans (todo_id);

CREATE INDEX assistant_entries_type ON assistant_entries ((body ->> 'type'), at, id);
CREATE INDEX assistant_entries_status ON assistant_entries ((body ->> 'status'), at, id);

CREATE TABLE resource_fence_tokens (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    value INTEGER NOT NULL CHECK (value >= 0)
) STRICT;
INSERT INTO resource_fence_tokens (id, value) VALUES (1, 0);

CREATE TABLE resource_lease_sequence (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    value INTEGER NOT NULL CHECK (value >= 0)
) STRICT;
INSERT INTO resource_lease_sequence (id, value) VALUES (1, 0);

-- The importer retains the original migration history separately from SQLite's own ledger.
CREATE TABLE IF NOT EXISTS legacy_schema_migrations (
    version INTEGER NOT NULL,
    name TEXT NOT NULL,
    applied_at TEXT NOT NULL,
    part TEXT
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS legacy_schema_migrations_version_part
    ON legacy_schema_migrations (version, coalesce(part, ''));

CREATE TABLE IF NOT EXISTS legacy_pg_sequences (
    name TEXT PRIMARY KEY,
    last_value INTEGER NOT NULL,
    is_called INTEGER NOT NULL CHECK (is_called IN (0, 1))
) STRICT;

CREATE TRIGGER assistant_views_row_revision AFTER UPDATE ON assistant_views
WHEN NEW.row_revision = OLD.row_revision
BEGIN
    UPDATE assistant_views SET row_revision = OLD.row_revision + 1 WHERE id = NEW.id;
END;

-- Entries are append-only, including their corrections.
CREATE TRIGGER assistant_entries_no_update BEFORE UPDATE ON assistant_entries
BEGIN
    SELECT RAISE(ABORT, 'assistant entries are immutable');
END;

CREATE TRIGGER assistant_entries_no_delete BEFORE DELETE ON assistant_entries
BEGIN
    SELECT RAISE(ABORT, 'assistant entries are immutable');
END;

-- A durable node state write acknowledges creation regardless of RPC/event arrival order.
CREATE TRIGGER node_session_creation_insert AFTER INSERT ON node_sessions
WHEN NEW.creation_id <> '' AND NEW.incarnation <> ''
BEGIN
    INSERT INTO session_creation_receipts (machine_id, session_id, creation_id, incarnation)
    VALUES (NEW.machine_id, NEW.session_id, NEW.creation_id, NEW.incarnation)
    ON CONFLICT (machine_id, session_id) DO NOTHING;
    INSERT INTO session_share_ownership
        (machine_id, session_id, issuer, owner_subject, incarnation, assignment_generation, creation_id)
    SELECT NEW.machine_id, NEW.session_id, i.issuer, i.owner_subject, i.incarnation, i.assignment_generation, i.creation_id
      FROM session_creation_intents i
      JOIN session_creation_receipts r USING (machine_id, creation_id, incarnation)
     WHERE i.machine_id = NEW.machine_id AND i.creation_id = NEW.creation_id
       AND i.incarnation = NEW.incarnation AND r.session_id = NEW.session_id
    ON CONFLICT (machine_id, session_id) DO NOTHING;
END;

CREATE TRIGGER node_session_creation_update AFTER UPDATE ON node_sessions
WHEN NEW.creation_id <> '' AND NEW.incarnation <> ''
BEGIN
    INSERT INTO session_creation_receipts (machine_id, session_id, creation_id, incarnation)
    VALUES (NEW.machine_id, NEW.session_id, NEW.creation_id, NEW.incarnation)
    ON CONFLICT (machine_id, session_id) DO NOTHING;
    INSERT INTO session_share_ownership
        (machine_id, session_id, issuer, owner_subject, incarnation, assignment_generation, creation_id)
    SELECT NEW.machine_id, NEW.session_id, i.issuer, i.owner_subject, i.incarnation, i.assignment_generation, i.creation_id
      FROM session_creation_intents i
      JOIN session_creation_receipts r USING (machine_id, creation_id, incarnation)
     WHERE i.machine_id = NEW.machine_id AND i.creation_id = NEW.creation_id
       AND i.incarnation = NEW.incarnation AND r.session_id = NEW.session_id
    ON CONFLICT (machine_id, session_id) DO NOTHING;
END;

-- Lifecycle revisions are allocated by the same write transaction as the business transition.
CREATE TRIGGER agent_lifecycle_interaction_insert AFTER INSERT ON interactions
WHEN NEW.machine_id <> '' AND NEW.session_id <> ''
BEGIN
    INSERT INTO agent_lifecycle_events
        (machine_id, session_id, kind, occurred_at, source, source_ref, confidence, todo_id)
    VALUES (NEW.machine_id, NEW.session_id, 'wait.opened', NEW.created_at, 'interaction', NEW.id, 'confirmed',
        coalesce((SELECT todo_id FROM todo_agents WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id
            AND linked_at <= NEW.created_at AND (released_at IS NULL OR released_at > NEW.created_at)
            ORDER BY linked_at DESC LIMIT 1), ''))
    ON CONFLICT (machine_id, session_id, incarnation, kind, source, source_ref) DO NOTHING;
END;

CREATE TRIGGER agent_lifecycle_interaction_update AFTER UPDATE ON interactions
WHEN NEW.machine_id <> '' AND NEW.session_id <> '' AND OLD.status = 'pending' AND NEW.status <> 'pending'
BEGIN
    INSERT INTO agent_lifecycle_events
        (machine_id, session_id, kind, occurred_at, source, source_ref, outcome, confidence, todo_id)
    VALUES (NEW.machine_id, NEW.session_id, 'wait.resolved', coalesce(NEW.resolved_at, persona_now()), 'interaction', NEW.id,
        CASE WHEN NEW.status IN ('answered', 'resolved', 'expired', 'cancelled', 'dismissed', 'superseded', 'denied')
            THEN NEW.status ELSE 'closed' END, 'confirmed',
        coalesce((SELECT todo_id FROM todo_agents WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id
            AND linked_at <= NEW.created_at AND (released_at IS NULL OR released_at > NEW.created_at)
            ORDER BY linked_at DESC LIMIT 1), ''))
    ON CONFLICT (machine_id, session_id, incarnation, kind, source, source_ref) DO NOTHING;
END;

CREATE TRIGGER agent_lifecycle_child_insert AFTER INSERT ON todo_agents
WHEN NEW.source IN ('spawned', 'leader', 'worker', 'review') AND NEW.session_id <> '' AND NEW.start_error = ''
 AND NEW.released_at IS NULL AND NEW.dismissed_at IS NULL
BEGIN
    INSERT INTO agent_lifecycle_events
        (machine_id, session_id, kind, occurred_at, source, source_ref, confidence, todo_id)
    SELECT NEW.machine_id, NEW.session_id, 'child.linked', NEW.linked_at, 'todo_membership',
        persona_membership_ref(NEW.todo_id, NEW.linked_at), 'confirmed', NEW.todo_id
    WHERE NOT EXISTS (SELECT 1 FROM agent_lifecycle_events WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id
        AND occurred_at = NEW.linked_at AND todo_id = NEW.todo_id AND kind = 'child.linked' AND source = 'todo_membership')
    ON CONFLICT (machine_id, session_id, incarnation, kind, source, source_ref) DO NOTHING;
END;

CREATE TRIGGER agent_lifecycle_child_update AFTER UPDATE ON todo_agents
WHEN NEW.source IN ('spawned', 'leader', 'worker', 'review') AND NEW.session_id <> '' AND NEW.start_error = ''
 AND NEW.released_at IS NULL AND NEW.dismissed_at IS NULL
 AND NOT (OLD.source = NEW.source AND OLD.linked_at = NEW.linked_at
     AND OLD.released_at IS NULL AND OLD.dismissed_at IS NULL)
BEGIN
    INSERT INTO agent_lifecycle_events
        (machine_id, session_id, kind, occurred_at, source, source_ref, confidence, todo_id)
    SELECT NEW.machine_id, NEW.session_id, 'child.linked', NEW.linked_at, 'todo_membership',
        persona_membership_ref(NEW.todo_id, NEW.linked_at), 'confirmed', NEW.todo_id
    WHERE NOT EXISTS (SELECT 1 FROM agent_lifecycle_events WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id
        AND occurred_at = NEW.linked_at AND todo_id = NEW.todo_id AND kind = 'child.linked' AND source = 'todo_membership')
    ON CONFLICT (machine_id, session_id, incarnation, kind, source, source_ref) DO NOTHING;
END;
