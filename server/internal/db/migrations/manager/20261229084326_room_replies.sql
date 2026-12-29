ALTER TABLE room_lines ADD COLUMN collected INTEGER NOT NULL DEFAULT 0 CHECK (collected IN (0, 1));
UPDATE room_lines SET collected = 1 WHERE by_assistant = 1 AND kind = 'said';
ALTER TABLE room_lines ADD COLUMN call_names TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(call_names));
CREATE INDEX IF NOT EXISTS room_open_calls ON room_lines(room_id, side_id, seq) WHERE by_assistant = 1 AND collected = 0 AND call_names <> '[]';
ALTER TABLE rooms ADD COLUMN pending_call TEXT NOT NULL DEFAULT '';
ALTER TABLE room_lines ADD COLUMN task_call TEXT NOT NULL DEFAULT '';
