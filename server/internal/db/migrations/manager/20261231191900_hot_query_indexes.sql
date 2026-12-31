-- Indexes for hot Manager read queries.

CREATE INDEX IF NOT EXISTS a2a_messages_owner_starts
    ON a2a_messages (owner_key, created_at DESC, id DESC)
    WHERE json_type(body, '$.start') IS NOT NULL;

CREATE INDEX IF NOT EXISTS interactions_session_only
    ON interactions (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS room_lines_waiting
    ON room_lines (held)
    WHERE seq IS NULL AND held = 'five_seconds';

CREATE INDEX IF NOT EXISTS node_sessions_creation
    ON node_sessions (machine_id, creation_id)
    WHERE creation_id <> '';
