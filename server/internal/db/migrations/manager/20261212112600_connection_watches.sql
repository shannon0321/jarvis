-- Durable local observations are part of the approval transaction. No request body is retained.
CREATE TABLE IF NOT EXISTS a2a_connection_watches (
    operation_id TEXT PRIMARY KEY REFERENCES a2a_connection_operations(operation_id),
    machine TEXT NOT NULL,
    session TEXT NOT NULL,
    instance TEXT NOT NULL,
    deadline TEXT NOT NULL,
    device TEXT NOT NULL,
    result TEXT NOT NULL DEFAULT '',
    delivered INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX IF NOT EXISTS a2a_pending_watches ON a2a_connection_watches (delivered, deadline);
