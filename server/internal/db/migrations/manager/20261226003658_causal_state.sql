CREATE TABLE session_causal_state (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    turn_id TEXT NOT NULL DEFAULT '',
    root_id TEXT NOT NULL DEFAULT '',
    dispatch_gen INTEGER NOT NULL DEFAULT 0 CHECK (dispatch_gen IN (0, 1)),
    trust TEXT NOT NULL DEFAULT 'internal' CHECK (trust IN ('owner', 'internal', 'external_untrusted')),
    source_event TEXT NOT NULL DEFAULT '',
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    opening TEXT NOT NULL DEFAULT 'null' CHECK (json_type(opening) IN ('null', 'object')),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (machine_id, session_id)
) STRICT;

ALTER TABLE a2a_messages ADD COLUMN causal_root_id TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_messages ADD COLUMN causal_gen INTEGER NOT NULL DEFAULT 0 CHECK (causal_gen IN (0, 1));
ALTER TABLE a2a_messages ADD COLUMN causal_trust TEXT NOT NULL DEFAULT '' CHECK (causal_trust IN ('', 'owner', 'internal', 'external_untrusted'));

ALTER TABLE a2a_spawn_turns ADD COLUMN causal_root_id TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_spawn_turns ADD COLUMN causal_gen INTEGER NOT NULL DEFAULT 0 CHECK (causal_gen IN (0, 1));
ALTER TABLE a2a_spawn_turns ADD COLUMN causal_trust TEXT NOT NULL DEFAULT '' CHECK (causal_trust IN ('', 'owner', 'internal', 'external_untrusted'));

CREATE TRIGGER session_causal_archive_insert AFTER INSERT ON session_archives
WHEN NEW.archived = 1
BEGIN
    DELETE FROM session_causal_state
    WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id;
END;

CREATE TRIGGER session_causal_archive_update AFTER UPDATE OF archived ON session_archives
WHEN NEW.archived = 1
BEGIN
    DELETE FROM session_causal_state
    WHERE machine_id = NEW.machine_id AND session_id = NEW.session_id;
END;

CREATE TRIGGER session_causal_delete_insert AFTER INSERT ON settings
WHEN NEW.key = 'assistant.deleted_conversations'
BEGIN
    DELETE FROM session_causal_state
    WHERE (machine_id, session_id) IN (
        SELECT json_extract(pair, '$[0]'), json_extract(pair, '$[1]')
        FROM (SELECT CASE WHEN json_valid(key) THEN key END AS pair FROM json_each(NEW.value))
    );
END;

CREATE TRIGGER session_causal_delete_update AFTER UPDATE OF value ON settings
WHEN NEW.key = 'assistant.deleted_conversations'
BEGIN
    DELETE FROM session_causal_state
    WHERE (machine_id, session_id) IN (
        SELECT json_extract(pair, '$[0]'), json_extract(pair, '$[1]')
        FROM (SELECT CASE WHEN json_valid(key) THEN key END AS pair FROM json_each(NEW.value))
    );
END;
