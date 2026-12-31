-- NULL on a pre-journal claim means dispatch cannot be ruled out.
-- An empty ID is a reservation. Only a dispatch can cross the wire.
ALTER TABLE conversation_switches ADD COLUMN dispatch_id TEXT;

-- Keep the same table, identity, indices and rows while allowing an encoded
-- input up to the message body limit. SQLite requires replacing the CHECK.
CREATE TABLE conversation_inputs_next (
    logical_machine TEXT NOT NULL,
    logical_session TEXT NOT NULL,
    client_msg_id TEXT NOT NULL,
    position INTEGER PRIMARY KEY AUTOINCREMENT,
    epoch INTEGER NOT NULL,
    payload BLOB NOT NULL CHECK (octet_length(payload) <= 33554432),
    payload_hash BLOB NOT NULL CHECK (octet_length(payload_hash) = 32),
    state TEXT DEFAULT 'queued' NOT NULL CHECK (state IN ('queued','sending','accepted','in_doubt','rejected','cancelled')),
    dispatch_id TEXT,
    accepted_at TEXT,
    applied_at TEXT,
    UNIQUE (logical_machine,logical_session,client_msg_id),
    FOREIGN KEY (logical_machine,logical_session) REFERENCES logical_conversations(machine_id,session_id) ON DELETE CASCADE
) STRICT;
INSERT INTO conversation_inputs_next
    (logical_machine,logical_session,client_msg_id,position,epoch,payload,payload_hash,state)
SELECT logical_machine,logical_session,client_msg_id,position,epoch,payload,payload_hash,state
FROM conversation_inputs;
DROP TABLE conversation_inputs;
ALTER TABLE conversation_inputs_next RENAME TO conversation_inputs;
CREATE INDEX conversation_inputs_queue ON conversation_inputs (logical_machine,logical_session,position) WHERE state='queued';
