CREATE TABLE transcript_receipts (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    receipt_id TEXT NOT NULL,
    snapshot TEXT NOT NULL CHECK (json_valid(snapshot)),
    PRIMARY KEY (machine_id, session_id, receipt_id)
) STRICT;
