ALTER TABLE session_views ADD COLUMN last_read_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_views ADD COLUMN last_read_history TEXT NOT NULL DEFAULT '';
