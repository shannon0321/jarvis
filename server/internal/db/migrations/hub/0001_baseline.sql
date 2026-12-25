-- SQLite v1 baseline for the hub database.

CREATE TABLE admin_credentials (
    id INTEGER DEFAULT 1 NOT NULL,
    password_hash TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT admin_credentials_id_check CHECK ((id = 1)),
    CONSTRAINT admin_credentials_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE admin_sessions (
    id_hash TEXT NOT NULL,
    csrf TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    expires_at TEXT NOT NULL,
    source TEXT DEFAULT '' NOT NULL,
    user_agent TEXT DEFAULT '' NOT NULL,
    CONSTRAINT admin_sessions_pkey PRIMARY KEY (id_hash)
) STRICT;

CREATE TABLE bus_identities (
    id TEXT NOT NULL,
    role TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    token_hash TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    host TEXT DEFAULT '' NOT NULL,
    os TEXT DEFAULT '' NOT NULL,
    arch TEXT DEFAULT '' NOT NULL,
    deploy TEXT DEFAULT '' NOT NULL,
    version TEXT DEFAULT '' NOT NULL,
    last_seen TEXT,
    CONSTRAINT bus_identities_pkey PRIMARY KEY (id),
    CONSTRAINT bus_identities_token_hash_key UNIQUE (token_hash)
) STRICT;

CREATE TABLE client_ops (
    id TEXT NOT NULL,
    device_id TEXT DEFAULT '' NOT NULL,
    kind TEXT NOT NULL,
    target TEXT NOT NULL CHECK (json_valid(target)),
    digest TEXT NOT NULL,
    state TEXT DEFAULT 'pending' NOT NULL,
    result TEXT CHECK (result IS NULL OR (json_valid(result))),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT client_ops_state_check CHECK ((state IN ('pending', 'done', 'failed', 'unknown'))),
    CONSTRAINT client_ops_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE client_password (
    id INTEGER NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    revision TEXT NOT NULL,
    server_keys BLOB NOT NULL,
    credential_id BLOB NOT NULL,
    record BLOB NOT NULL,
    CONSTRAINT client_password_id_check CHECK ((id = 1)),
    CONSTRAINT client_password_pkey PRIMARY KEY (id)
) STRICT;

CREATE TABLE connector_credentials (
    machine_id TEXT NOT NULL,
    fp TEXT NOT NULL,
    token TEXT NOT NULL,
    version TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT connector_credentials_pkey PRIMARY KEY (machine_id)
) STRICT;

CREATE TABLE device_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id TEXT NOT NULL,
    connected_at TEXT NOT NULL,
    disconnected_at TEXT,
    reason TEXT,
    source TEXT NOT NULL,
    heartbeat_interval INTEGER NOT NULL,
    CONSTRAINT device_sessions_check CHECK (((disconnected_at IS NULL) = (reason IS NULL))),
    CONSTRAINT device_sessions_check1 CHECK ((disconnected_at >= connected_at)),
    CONSTRAINT device_sessions_device_id_check CHECK ((device_id <> '')),
    CONSTRAINT device_sessions_heartbeat_interval_check CHECK ((heartbeat_interval > 0)),
    CONSTRAINT device_sessions_reason_check CHECK ((reason IN ('pong_timeout', 'closed', 'replaced', 'hub_stopped', 'error')))
) STRICT;

CREATE TABLE device_tokens (
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    role TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    last_seen TEXT,
    revoked_at TEXT,
    machine_id TEXT,
    scopes TEXT CHECK (scopes IS NULL OR (json_valid(scopes) AND json_type(scopes) = 'array')),
    CONSTRAINT device_tokens_pkey PRIMARY KEY (id),
    CONSTRAINT device_tokens_token_hash_key UNIQUE (token_hash)
) STRICT;

CREATE TABLE devices (
    device_id TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    kind TEXT DEFAULT '' NOT NULL,
    apns_token TEXT DEFAULT '' NOT NULL,
    apns_env TEXT DEFAULT '' NOT NULL,
    topic TEXT DEFAULT '' NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    prefs TEXT CHECK (prefs IS NULL OR (json_valid(prefs))),
    credential_id TEXT DEFAULT '' NOT NULL,
    push_key TEXT DEFAULT '' NOT NULL,
    relay_url TEXT DEFAULT '' NOT NULL,
    relay_grant TEXT DEFAULT '' NOT NULL,
    credential TEXT DEFAULT '' NOT NULL,
    locale TEXT DEFAULT '' NOT NULL,
    relay_error TEXT DEFAULT '' NOT NULL,
    features TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(features) AND json_type(features) = 'array'),
    registered_at TEXT DEFAULT (persona_now()) NOT NULL,
    last_push_at TEXT,
    voip_token TEXT DEFAULT '' NOT NULL,
    voip_grant TEXT DEFAULT '' NOT NULL,
    voip_error TEXT DEFAULT '' NOT NULL,
    CONSTRAINT devices_pkey PRIMARY KEY (device_id)
) STRICT;

CREATE TABLE handed_over (
    manager TEXT NOT NULL,
    id TEXT NOT NULL,
    at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT handed_over_pkey PRIMARY KEY (manager, id)
) STRICT;

CREATE TABLE hub_push_sent (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    push_id TEXT NOT NULL,
    at TEXT NOT NULL,
    level TEXT DEFAULT '' NOT NULL,
    related_key TEXT DEFAULT '' NOT NULL,
    manager TEXT DEFAULT '' NOT NULL,
    CONSTRAINT hub_push_sent_push_id_key UNIQUE (push_id)
) STRICT;

CREATE TABLE hub_settings (
    key TEXT NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT hub_settings_pkey PRIMARY KEY (key)
) STRICT;

CREATE TABLE live_activities (
    device_id TEXT NOT NULL,
    activity_id TEXT DEFAULT '' NOT NULL,
    push_token TEXT DEFAULT '' NOT NULL,
    push_to_start_token TEXT DEFAULT '' NOT NULL,
    started_at TEXT,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT live_activities_pkey PRIMARY KEY (device_id)
) STRICT;

CREATE TABLE live_activity_start_budget (
    device_id TEXT NOT NULL,
    claimed_at TEXT NOT NULL,
    next_start_at TEXT NOT NULL,
    CONSTRAINT live_activity_start_budget_pkey PRIMARY KEY (device_id),
    CONSTRAINT live_activity_start_budget_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(device_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE lock_tests (
    test_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    device_session_id INTEGER,
    created_at TEXT NOT NULL,
    due_at TEXT NOT NULL,
    sent_at TEXT,
    received_at TEXT,
    notification_shown INTEGER CHECK (notification_shown IN (0, 1)),
    status TEXT DEFAULT 'scheduled' NOT NULL,
    CONSTRAINT lock_tests_check CHECK ((due_at >= created_at)),
    CONSTRAINT lock_tests_check1 CHECK (((received_at IS NULL) OR (sent_at IS NOT NULL))),
    CONSTRAINT lock_tests_device_id_check CHECK ((device_id <> '')),
    CONSTRAINT lock_tests_status_check CHECK ((status IN ('scheduled', 'sent', 'received', 'unavailable', 'interrupted'))),
    CONSTRAINT lock_tests_pkey PRIMARY KEY (test_id),
    CONSTRAINT lock_tests_device_session_id_fkey FOREIGN KEY (device_session_id) REFERENCES device_sessions(id) ON DELETE SET NULL
) STRICT;

CREATE TABLE machine_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    machine_id TEXT NOT NULL,
    action TEXT NOT NULL,
    actor TEXT DEFAULT '' NOT NULL,
    detail TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(detail)),
    at TEXT DEFAULT (persona_now()) NOT NULL
) STRICT;

CREATE TABLE machine_trust (
    machine_id TEXT NOT NULL,
    state TEXT NOT NULL,
    added_by TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    confirmed_at TEXT,
    CONSTRAINT machine_trust_state_check CHECK ((state IN ('pending', 'confirmed'))),
    CONSTRAINT machine_trust_pkey PRIMARY KEY (machine_id)
) STRICT;

CREATE TABLE manager_install_codes (
    code_hash TEXT NOT NULL,
    manager_id TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    CONSTRAINT manager_install_codes_pkey PRIMARY KEY (code_hash)
) STRICT;

CREATE TABLE mesh_group (
    hub_id TEXT NOT NULL,
    center TEXT NOT NULL,
    term INTEGER DEFAULT 0 NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT mesh_group_pkey PRIMARY KEY (hub_id)
) STRICT;

CREATE TABLE owner_bindings (
    credential_id TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    revision INTEGER DEFAULT 1 NOT NULL,
    retired_at TEXT,
    CONSTRAINT owner_bindings_revision_check CHECK ((revision > 0)),
    CONSTRAINT owner_bindings_pkey PRIMARY KEY (credential_id),
    CONSTRAINT owner_bindings_issuer_subject_fkey FOREIGN KEY (issuer, subject) REFERENCES owner_subjects(issuer, subject)
) STRICT;

CREATE TABLE owner_enrollment_audit (
    audit_id TEXT DEFAULT (persona_uuid()) NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    credential_id TEXT,
    revision INTEGER NOT NULL,
    action TEXT NOT NULL,
    administrator TEXT NOT NULL,
    reason TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT owner_enrollment_audit_action_check CHECK ((action IN ('subject_created', 'enrolled', 'enrollment_confirmed', 'credential_revoked'))),
    CONSTRAINT owner_enrollment_audit_pkey PRIMARY KEY (audit_id)
) STRICT;

CREATE TABLE owner_subjects (
    issuer TEXT NOT NULL,
    subject TEXT DEFAULT (persona_uuid()) NOT NULL,
    label TEXT NOT NULL,
    revision INTEGER DEFAULT 1 NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT owner_subjects_label_check CHECK (((length(label) >= 1) AND (length(label) <= 120))),
    CONSTRAINT owner_subjects_revision_check CHECK ((revision > 0)),
    CONSTRAINT owner_subjects_pkey PRIMARY KEY (issuer, subject)
) STRICT;

CREATE TABLE pair_tokens (
    token_hash TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    device_id TEXT,
    machine_id TEXT,
    CONSTRAINT pair_tokens_pkey PRIMARY KEY (token_hash)
) STRICT;

CREATE TABLE peer_codes (
    code_hash TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    hub_id TEXT,
    CONSTRAINT peer_codes_pkey PRIMARY KEY (code_hash)
) STRICT;

CREATE TABLE peers (
    hub_id TEXT NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    fp TEXT NOT NULL,
    endpoints TEXT DEFAULT '[]' NOT NULL CHECK (json_valid(endpoints)),
    token TEXT NOT NULL,
    credential_id TEXT NOT NULL,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT peers_pkey PRIMARY KEY (hub_id)
) STRICT;

CREATE TABLE phone_tools (
    name TEXT NOT NULL,
    description TEXT DEFAULT '' NOT NULL,
    input_schema TEXT DEFAULT '{}' NOT NULL CHECK (json_valid(input_schema)),
    "position" INTEGER DEFAULT 0 NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    device_id TEXT DEFAULT 'legacy' NOT NULL,
    platform TEXT DEFAULT '' NOT NULL,
    credential_id TEXT DEFAULT '' NOT NULL,
    CONSTRAINT phone_tools_pkey PRIMARY KEY (device_id, name)
) STRICT;

CREATE TABLE phone_write_queue (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    id TEXT NOT NULL,
    tool TEXT NOT NULL,
    args TEXT NOT NULL CHECK (json_valid(args)),
    state TEXT DEFAULT 'queued' NOT NULL,
    result TEXT CHECK (result IS NULL OR (json_valid(result))),
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    updated_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT phone_write_queue_args_check CHECK ((json_type(args) = 'object')),
    CONSTRAINT phone_write_queue_state_check CHECK ((state IN ('queued', 'delivering', 'succeeded', 'declined', 'uncertain', 'cancelled', 'failed'))),
    CONSTRAINT phone_write_queue_id_key UNIQUE (id)
) STRICT;

CREATE TABLE push_device_retirements (
    device_id TEXT NOT NULL,
    canonical_id TEXT NOT NULL,
    credential_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    push_key_hash TEXT NOT NULL,
    target_hash TEXT NOT NULL,
    topic TEXT NOT NULL,
    apns_env TEXT NOT NULL,
    retired_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT push_device_retirements_pkey PRIMARY KEY (device_id)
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

CREATE TABLE share_machine_authorities (
    issuer TEXT NOT NULL,
    machine_id TEXT NOT NULL,
    manager_id TEXT NOT NULL,
    generation TEXT NOT NULL,
    retired_at TEXT,
    CONSTRAINT share_machine_authorities_pkey PRIMARY KEY (issuer, machine_id)
) STRICT;

CREATE TABLE share_manager_routes (
    manager_id TEXT NOT NULL,
    routing_handle BLOB NOT NULL,
    retired_at TEXT,
    created_at TEXT DEFAULT (persona_now()) NOT NULL,
    CONSTRAINT share_manager_routes_routing_handle_check CHECK ((octet_length(routing_handle) = 16)),
    CONSTRAINT share_manager_routes_pkey PRIMARY KEY (routing_handle)
) STRICT;

CREATE INDEX admin_sessions_expires ON admin_sessions (expires_at);

CREATE INDEX client_ops_created_at_idx ON client_ops (created_at);

CREATE INDEX client_ops_pending ON client_ops (id) WHERE (state = 'pending');

CREATE INDEX device_sessions_device_time ON device_sessions (device_id, connected_at);

CREATE INDEX device_sessions_disconnected ON device_sessions (disconnected_at);

CREATE INDEX handed_over_at ON handed_over (at);

CREATE INDEX lock_tests_created ON lock_tests (created_at);

CREATE INDEX lock_tests_due ON lock_tests (due_at) WHERE (status = 'scheduled');

CREATE INDEX machine_audit_machine ON machine_audit (machine_id, at);

CREATE INDEX manager_install_codes_manager ON manager_install_codes (manager_id);

CREATE INDEX phone_tools_credential ON phone_tools (credential_id);

CREATE INDEX phone_write_queue_completed ON phone_write_queue (updated_at) WHERE (state NOT IN ('queued', 'delivering'));

CREATE INDEX phone_write_queue_pending ON phone_write_queue (sequence) WHERE (state IN ('queued', 'delivering'));

CREATE INDEX IF NOT EXISTS sent_messages_created ON sent_messages (created_at);

CREATE INDEX IF NOT EXISTS sent_messages_machine_echo_created ON sent_messages (machine_id, created_at) WHERE (echo IS NOT NULL);

CREATE UNIQUE INDEX share_manager_active_route ON share_manager_routes (manager_id) WHERE (retired_at IS NULL);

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

-- Retiring a credential also fences its current owner binding in this transaction.
CREATE TRIGGER device_owner_revoked AFTER UPDATE OF revoked_at ON device_tokens
WHEN OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL
BEGIN
    INSERT INTO owner_enrollment_audit (issuer, subject, credential_id, revision, action, administrator, reason, created_at)
    SELECT issuer, subject, credential_id, revision + 1, 'credential_revoked', 'system', 'Credential revoked', NEW.revoked_at
      FROM owner_bindings WHERE credential_id = NEW.id AND retired_at IS NULL;
    UPDATE owner_bindings SET retired_at = NEW.revoked_at, revision = revision + 1
      WHERE credential_id = NEW.id AND retired_at IS NULL;
END;

-- Routing handles and machine authority remain retired after the manager reconnects.
CREATE TRIGGER share_manager_removed AFTER DELETE ON bus_identities
BEGIN
    UPDATE share_manager_routes SET retired_at = persona_now() WHERE manager_id = OLD.id AND retired_at IS NULL;
    UPDATE share_machine_authorities SET retired_at = persona_now() WHERE manager_id = OLD.id AND retired_at IS NULL;
END;

-- A guarded enrollment may clear a retirement before saving the registration.
CREATE TRIGGER device_retired_insert BEFORE INSERT ON devices
WHEN NOT EXISTS (SELECT 1 FROM devices WHERE device_id = NEW.device_id)
 AND (EXISTS (SELECT 1 FROM push_device_retirements WHERE device_id = NEW.device_id)
   OR EXISTS (SELECT 1 FROM device_tokens
       WHERE id = coalesce(nullif(NEW.credential_id, ''), NEW.credential) AND revoked_at IS NOT NULL))
BEGIN
    SELECT RAISE(ABORT, 'push registration was superseded');
END;

CREATE TRIGGER device_retired_update BEFORE UPDATE ON devices
WHEN EXISTS (SELECT 1 FROM push_device_retirements WHERE device_id = NEW.device_id)
  OR EXISTS (SELECT 1 FROM device_tokens
      WHERE id = coalesce(nullif(NEW.credential_id, ''), NEW.credential) AND revoked_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'push registration was superseded');
END;

CREATE TRIGGER devices_guarded_delete BEFORE DELETE ON devices
WHEN NOT EXISTS (SELECT 1 FROM push_device_retirements WHERE device_id = OLD.device_id)
 AND NOT EXISTS (SELECT 1 FROM device_tokens
     WHERE id = coalesce(nullif(OLD.credential_id, ''), OLD.credential) AND revoked_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'push retirement requires a guarded writer');
END;

CREATE TRIGGER live_activity_retired_insert BEFORE INSERT ON live_activities
WHEN EXISTS (SELECT 1 FROM push_device_retirements WHERE device_id = NEW.device_id)
BEGIN
    SELECT RAISE(ABORT, 'push registration was superseded');
END;

CREATE TRIGGER live_activity_retired_update BEFORE UPDATE ON live_activities
WHEN EXISTS (SELECT 1 FROM push_device_retirements WHERE device_id = NEW.device_id)
BEGIN
    SELECT RAISE(ABORT, 'push registration was superseded');
END;
