-- Groups (assistant/rooms): a room with a name and more than two people. It has no link of its own: its frames travel
-- over the links its host has with each member.
ALTER TABLE rooms ADD COLUMN name TEXT NOT NULL DEFAULT '';  -- '' for a chat of two
ALTER TABLE room_people ADD COLUMN left_at TEXT;             -- out of a group; the row stays, for its old lines
ALTER TABLE room_people ADD COLUMN groups INTEGER NOT NULL DEFAULT 0 CHECK (groups IN (0, 1)); -- on a link: their version knows groups
CREATE INDEX IF NOT EXISTS room_lines_questions ON room_lines (room_id, seq) WHERE kind IN ('ask', 'answer');
