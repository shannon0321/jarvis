CREATE INDEX IF NOT EXISTS room_lines_task
    ON room_lines(room_id, json_extract(body, '$.room_task_id'), seq) WHERE kind = 'room_task';

-- Private to this installation. The create line owns the lifetime of the binding.
CREATE TABLE IF NOT EXISTS room_task_steps (
    todo_id TEXT PRIMARY KEY,
    room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    room_task_id TEXT NOT NULL REFERENCES room_lines(id) ON DELETE CASCADE,
    step_id TEXT NOT NULL UNIQUE,
    version INTEGER NOT NULL DEFAULT 0
) STRICT;

ALTER TABLE room_lines ADD COLUMN exchange_stopped INTEGER NOT NULL DEFAULT 0 CHECK (exchange_stopped IN (0, 1));
ALTER TABLE room_lines ADD COLUMN proposal_origin TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS room_pending_proposals ON room_lines(room_id,seq) WHERE proposal_origin<>'';
