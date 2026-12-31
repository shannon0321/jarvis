-- A worker keeps its restricted role after a rule changes or its session is archived.
-- Only the current session holds the rule's reuse key.
CREATE TABLE IF NOT EXISTS inbox_agents (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('worker','read_only')),
    reuse_key TEXT UNIQUE,
    PRIMARY KEY (machine_id, session_id)
) STRICT;
