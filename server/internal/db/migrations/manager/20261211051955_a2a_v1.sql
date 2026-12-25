ALTER TABLE a2a_peers ADD COLUMN binding TEXT NOT NULL DEFAULT 'persona-push-v1'
    CHECK (binding IN ('persona-push-v1', 'standard-a2a-v1', 'reverse-pull-lease'));
ALTER TABLE a2a_peers ADD COLUMN trust_zone TEXT NOT NULL DEFAULT 'external' CHECK (trust_zone IN ('paired', 'external'));
ALTER TABLE a2a_peers ADD COLUMN egress_policy TEXT NOT NULL DEFAULT 'public_only'
    CHECK (egress_policy IN ('public_only', 'allow_private', 'allow_loopback'));
ALTER TABLE a2a_peers ADD COLUMN card_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(card_json));
ALTER TABLE a2a_peers ADD COLUMN card_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_peers ADD COLUMN approved_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_peers ADD COLUMN approved_card_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(approved_card_json));
ALTER TABLE a2a_peers ADD COLUMN review_state TEXT NOT NULL DEFAULT ''
    CHECK (review_state IN ('', 'approved', 'pending_review'));
ALTER TABLE a2a_peers ADD COLUMN jws_mode TEXT NOT NULL DEFAULT 'verify_if_present'
    CHECK (jws_mode IN ('off', 'verify_if_present', 'required'));
ALTER TABLE a2a_peers ADD COLUMN pinned_thumbprint TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_peers ADD COLUMN v1_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(v1_json) AND json_type(v1_json) = 'object');

CREATE TABLE IF NOT EXISTS a2a_peer_credentials (
    peer_id TEXT NOT NULL,
    scheme_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('bearer', 'basic', 'api_key', 'oauth2_client_credentials')),
    interface_origin TEXT NOT NULL,
    config_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json) AND json_type(config_json) = 'object'),
    secret_sealed TEXT NOT NULL DEFAULT '',
    token_sealed TEXT NOT NULL DEFAULT '',
    token_expires_at TEXT,
    fingerprint TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now()),
    PRIMARY KEY (peer_id, scheme_id)
) STRICT;

ALTER TABLE external_a2a_tasks ADD COLUMN binding TEXT NOT NULL DEFAULT 'persona-push-v1';
ALTER TABLE external_a2a_tasks ADD COLUMN a2a_state TEXT NOT NULL DEFAULT '';
ALTER TABLE external_a2a_tasks ADD COLUMN context_id TEXT NOT NULL DEFAULT '';
ALTER TABLE external_a2a_tasks ADD COLUMN skill_hint TEXT NOT NULL DEFAULT '';
ALTER TABLE external_a2a_tasks ADD COLUMN messages_json TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(messages_json) AND json_type(messages_json) = 'array');
ALTER TABLE external_a2a_tasks ADD COLUMN lease_id TEXT NOT NULL DEFAULT '';
ALTER TABLE external_a2a_tasks ADD COLUMN lease_expires_at TEXT;
ALTER TABLE external_a2a_tasks ADD COLUMN cancel_requested INTEGER NOT NULL DEFAULT 0 CHECK (cancel_requested IN (0, 1));

CREATE INDEX IF NOT EXISTS external_a2a_tasks_lease ON external_a2a_tasks (peer_id, binding, state, lease_expires_at);

CREATE TABLE IF NOT EXISTS external_a2a_artifacts (
    task_id TEXT NOT NULL,
    artifact_id TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    parts_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(parts_json) AND json_type(parts_json) = 'array'),
    bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (task_id, artifact_id)
) STRICT;

CREATE TABLE IF NOT EXISTS a2a_audit (
    seq INTEGER PRIMARY KEY,
    at TEXT NOT NULL,
    envelope_id TEXT NOT NULL DEFAULT '',
    binding TEXT NOT NULL,
    trust_zone TEXT NOT NULL DEFAULT '',
    from_addr TEXT NOT NULL DEFAULT '',
    to_addr TEXT NOT NULL DEFAULT '',
    message_id TEXT NOT NULL DEFAULT '',
    task_id TEXT NOT NULL DEFAULT '',
    parts INTEGER NOT NULL DEFAULT 0,
    bytes INTEGER NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX IF NOT EXISTS a2a_audit_at ON a2a_audit (at);
