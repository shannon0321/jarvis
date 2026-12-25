CREATE TABLE IF NOT EXISTS todo_reads (
    session TEXT NOT NULL,
    todo_id TEXT NOT NULL,
    spec_rev INTEGER NOT NULL DEFAULT 0,
    notes_hash TEXT NOT NULL DEFAULT '',
    compacted INTEGER NOT NULL DEFAULT 0 CHECK (compacted IN (0, 1)),
    read_at TEXT NOT NULL DEFAULT (persona_now()),
    PRIMARY KEY (session, todo_id)
) STRICT;

CREATE INDEX IF NOT EXISTS todo_reads_read_at ON todo_reads (read_at);
