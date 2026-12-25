CREATE INDEX IF NOT EXISTS a2a_launch_target ON a2a_messages(target_machine, target_session, created_at DESC, id DESC)
    WHERE json_type(body, '$.start') IS NOT NULL;

CREATE INDEX IF NOT EXISTS a2a_launch_parent_task ON a2a_messages(json_extract(body, '$.start.parent_task'))
    WHERE state <> 'failed' AND json_type(body, '$.start') IS NOT NULL;

CREATE TABLE IF NOT EXISTS a2a_spawn_turns (
    launch_id TEXT NOT NULL REFERENCES a2a_messages(id) ON DELETE CASCADE,
    input_id TEXT NOT NULL,
    pending INTEGER NOT NULL CHECK (pending >= 0),
    PRIMARY KEY (launch_id, input_id)
) STRICT;
