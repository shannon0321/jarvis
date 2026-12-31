-- A private conversation has one owner. Nothing here enters the shared exchange.
CREATE TABLE IF NOT EXISTS conversation_reactions (
    chat TEXT NOT NULL,
    target_id TEXT NOT NULL,
    emoji TEXT NOT NULL,
    PRIMARY KEY (chat, target_id, emoji)
) STRICT;

-- One current value per key. A removal stays until the message goes so offline peers catch up.
CREATE TABLE IF NOT EXISTS room_reactions (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id TEXT NOT NULL,
    target_id TEXT NOT NULL REFERENCES room_lines(id) ON DELETE CASCADE,
    side_id TEXT NOT NULL,
    emoji TEXT NOT NULL,
    active INTEGER NOT NULL CHECK (active IN (0, 1)),
    UNIQUE (target_id, side_id, emoji),
    FOREIGN KEY (room_id, side_id) REFERENCES room_people(room_id, side_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS room_reactions_changes ON room_reactions (room_id, revision);
ALTER TABLE room_people ADD COLUMN reaction_have INTEGER NOT NULL DEFAULT 0;
