-- A restored native history can outlive its adapter's cursor. Each native
-- occurrence has one publication record under its logical authority.
CREATE TABLE session_turn_receipts (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    epoch INTEGER NOT NULL,
    native_id TEXT NOT NULL,
    cursor INTEGER NOT NULL,
    published INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (machine_id, session_id, epoch, native_id),
    FOREIGN KEY (machine_id, session_id) REFERENCES session_views(machine_id, session_id)
        ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;
