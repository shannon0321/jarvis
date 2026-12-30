-- The first release with uninterrupted calls also installed manager
-- migration 20261230041022. Only compare local writes with this ledger.
-- A member may not have received the host's number for its call yet.
ALTER TABLE room_lines ADD COLUMN legacy_call INTEGER NOT NULL DEFAULT 0 CHECK (legacy_call IN (0, 1));
UPDATE room_lines SET legacy_call = 1
WHERE side_id = (SELECT json_extract(value, '$') FROM settings WHERE key = 'rooms.side')
    AND by_assistant = 1 AND collected = 0 AND call_names <> '[]'
    AND at < (SELECT applied_at FROM schema_migrations
              WHERE part = 'manager' AND version = 20261230041022);
