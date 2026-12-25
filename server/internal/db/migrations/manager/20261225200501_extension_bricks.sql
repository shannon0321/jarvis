-- The configuration bricks the owner's Agents assemble (tool policy, custom MCP sources, hooks): one row each. The
-- active definition stays in body while a wider candidate waits on the owner's card in pending_*, so a proposal never
-- changes what is in force.
CREATE TABLE IF NOT EXISTS extension_bricks (
    kind            TEXT NOT NULL CHECK (kind IN ('policy','source','hook')),
    id              TEXT NOT NULL,
    body            TEXT NOT NULL DEFAULT '',        -- active canonical JSON (empty if never approved)
    digest          TEXT NOT NULL DEFAULT '',        -- sha256(active body)
    approved_digest TEXT NOT NULL DEFAULT '',        -- sha256 approved by Owner; active iff digest != '' AND digest == approved_digest
    revision        INTEGER NOT NULL DEFAULT 0,      -- monotonic active revision
    sealed_env      TEXT NOT NULL DEFAULT '',        -- secretkey.Box sealed JSON map[string]string (listed in sealedTables)
    sealed_headers  TEXT NOT NULL DEFAULT '',        -- secretkey.Box sealed JSON map[string]string (listed in sealedTables)
    pending_body    TEXT NOT NULL DEFAULT '',        -- candidate JSON awaiting approval card
    pending_digest  TEXT NOT NULL DEFAULT '',        -- sha256(pending_body)
    pending_card_id TEXT NOT NULL DEFAULT '',        -- interaction ID of pending approval card
    paused          INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0,1)),
    paused_by       TEXT NOT NULL DEFAULT '',        -- '' | 'owner' | 'breaker'
    paused_reason   TEXT NOT NULL DEFAULT '',
    updated_at      TEXT NOT NULL,
    PRIMARY KEY (kind, id)
) STRICT;
