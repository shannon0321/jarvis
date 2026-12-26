CREATE TABLE session_causal_state (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    turn_id TEXT NOT NULL DEFAULT '',
    root_id TEXT NOT NULL DEFAULT '',
    dispatch_gen INTEGER NOT NULL DEFAULT 0 CHECK (dispatch_gen IN (0, 1)),
    trust TEXT NOT NULL DEFAULT 'internal' CHECK (trust IN ('owner', 'internal', 'external_untrusted')),
    source_event TEXT NOT NULL DEFAULT '',
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (machine_id, session_id)
) STRICT;

ALTER TABLE a2a_messages ADD COLUMN causal_root_id TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_messages ADD COLUMN causal_gen INTEGER NOT NULL DEFAULT 0 CHECK (causal_gen IN (0, 1));
ALTER TABLE a2a_messages ADD COLUMN causal_trust TEXT NOT NULL DEFAULT '' CHECK (causal_trust IN ('', 'owner', 'internal', 'external_untrusted'));

ALTER TABLE a2a_spawn_turns ADD COLUMN causal_root_id TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_spawn_turns ADD COLUMN causal_gen INTEGER NOT NULL DEFAULT 0 CHECK (causal_gen IN (0, 1));
ALTER TABLE a2a_spawn_turns ADD COLUMN causal_trust TEXT NOT NULL DEFAULT '' CHECK (causal_trust IN ('', 'owner', 'internal', 'external_untrusted'));

-- The archive writer updates its rollback mirror in the same transaction.
CREATE TRIGGER session_causal_archive_insert AFTER INSERT ON settings
WHEN NEW.key = 'sessions.archived'
BEGIN
    DELETE FROM session_causal_state
    WHERE EXISTS (
        SELECT 1 FROM json_each(NEW.value) AS entry
        WHERE json_extract(CASE WHEN json_valid(entry.key) THEN entry.key END, '$[0]') = machine_id
        AND json_extract(CASE WHEN json_valid(entry.key) THEN entry.key END, '$[1]') = session_id
        AND CASE WHEN entry.type = 'object' THEN json_extract(entry.value, '$.archived') END = 1
    );
END;

CREATE TRIGGER session_causal_prune AFTER UPDATE OF value ON settings
WHEN NEW.key IN ('sessions.archived', 'assistant.deleted_conversations')
BEGIN
    DELETE FROM session_causal_state
    WHERE EXISTS (
        SELECT 1 FROM json_each(NEW.value) AS entry
        WHERE json_extract(CASE WHEN json_valid(entry.key) THEN entry.key END, '$[0]') = machine_id
        AND json_extract(CASE WHEN json_valid(entry.key) THEN entry.key END, '$[1]') = session_id
        AND (NEW.key = 'assistant.deleted_conversations'
            OR CASE WHEN entry.type = 'object' THEN json_extract(entry.value, '$.archived') END = 1)
    );
END;
