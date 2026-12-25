CREATE TABLE IF NOT EXISTS assistant_conditions (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    state TEXT NOT NULL CHECK (json_valid(state))
) STRICT;
