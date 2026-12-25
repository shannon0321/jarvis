ALTER TABLE a2a_peers ADD COLUMN config_version INTEGER NOT NULL DEFAULT 1 CHECK (config_version > 0);
ALTER TABLE a2a_peers ADD COLUMN identity_generation INTEGER NOT NULL DEFAULT 1 CHECK (identity_generation > 0);
ALTER TABLE external_a2a_tasks ADD COLUMN identity_generation INTEGER NOT NULL DEFAULT 1 CHECK (identity_generation > 0);

-- The active generation is on a2a_peers. A retired grant stays here to prevent its reuse.
CREATE TABLE IF NOT EXISTS a2a_connection_identities (
    peer_id TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK (generation > 0),
    issuer TEXT NOT NULL DEFAULT '',
    manager_id TEXT NOT NULL DEFAULT '',
    credential_id TEXT NOT NULL DEFAULT '',
    verified_at TEXT,
    revoked_at TEXT,
    PRIMARY KEY (peer_id, generation),
    CHECK ((issuer = '' AND manager_id = '' AND credential_id = '') OR
           (issuer <> '' AND manager_id <> '' AND credential_id <> ''))
) STRICT;

CREATE UNIQUE INDEX IF NOT EXISTS a2a_bound_credential ON a2a_connection_identities (issuer, credential_id)
    WHERE credential_id <> '';

-- An older client could delete a peer while leaving its credentials or tasks behind.
INSERT OR IGNORE INTO a2a_connection_identities (peer_id, generation, revoked_at)
SELECT peer_id, 1, persona_now() FROM (
    SELECT peer_id FROM external_a2a_tasks UNION SELECT peer_id FROM a2a_peer_credentials
) WHERE peer_id NOT IN (SELECT id FROM a2a_peers);

CREATE TABLE IF NOT EXISTS a2a_connection_operations (
    operation_id TEXT PRIMARY KEY,
    digest TEXT NOT NULL CHECK (length(digest) = 64),
    peer_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    config_version INTEGER NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending','registered','verified','revoked','expired','declined','stale')),
    expires_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS a2a_operations_by_identity ON a2a_connection_operations (peer_id, generation, state);
