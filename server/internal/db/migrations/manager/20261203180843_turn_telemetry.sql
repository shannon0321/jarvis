CREATE TABLE IF NOT EXISTS conversation_turn_telemetry (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    history TEXT NOT NULL,
    input_id TEXT NOT NULL,
    input_seq INTEGER NOT NULL,
    through_seq INTEGER NOT NULL,
    quality INTEGER NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (machine_id, session_id, history, input_seq, input_id)
);
