-- Chats shared with a colleague (assistant/rooms), each side keeping its own copy. A line without a number is only
-- here; the host gives every line its number.
CREATE TABLE IF NOT EXISTS rooms (
    id TEXT PRIMARY KEY,
    host TEXT NOT NULL,                                   -- the side that numbers the lines
    session_id TEXT NOT NULL DEFAULT '',                  -- our assistant's conversation for this chat
    rev INTEGER NOT NULL DEFAULT 0,                       -- grows with every change that a page shows
    heard_seq INTEGER NOT NULL DEFAULT 0,                 -- the last line our assistant has read
    seen_seq INTEGER NOT NULL DEFAULT 0,                  -- the last line the owner has read
    muted INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0, 1)),
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    closed_at TEXT,
    closed_by TEXT NOT NULL DEFAULT '',                   -- the side that ended it
    removed_at TEXT                                       -- the owner removed it: it goes once its link has ended
) STRICT;

CREATE TABLE IF NOT EXISTS room_people (
    room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
    side_id TEXT NOT NULL,                                -- ours too
    profile TEXT NOT NULL CHECK (json_valid(profile) AND json_type(profile) = 'object'),
    agreed_at TEXT,                                       -- when this side's owner said the four words are the same
    link_sealed TEXT NOT NULL DEFAULT '',                 -- our link to them, sealed: key, and the caller's way there
    PRIMARY KEY (room_id, side_id)
) STRICT;

-- held: why a line has not left. taken: the owner took back a line that may have arrived; it is shown nowhere, and it
-- comes back if the host numbers it after all.
CREATE TABLE IF NOT EXISTS room_lines (
    id TEXT PRIMARY KEY,
    room_id TEXT NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
    seq INTEGER,                                          -- given by the host; NULL while the line is only here
    kind TEXT NOT NULL,                                   -- said, task, event; others come from newer versions
    side_id TEXT NOT NULL,
    by_assistant INTEGER NOT NULL CHECK (by_assistant IN (0, 1)),
    body TEXT NOT NULL CHECK (json_valid(body) AND json_type(body) = 'object'),
    held TEXT NOT NULL DEFAULT ''
        CHECK (held IN ('', 'five_seconds', 'for_assistant', 'private', 'secret', 'owner', 'taken')),
    todo_id TEXT NOT NULL DEFAULT '',                     -- our own task behind a card; never sent
    at TEXT NOT NULL,
    UNIQUE (room_id, seq)
) STRICT;
CREATE INDEX IF NOT EXISTS room_lines_unsent ON room_lines (room_id) WHERE seq IS NULL;
CREATE INDEX IF NOT EXISTS room_lines_card ON room_lines (todo_id) WHERE todo_id <> '';

ALTER TABLE todos ADD COLUMN room_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS todos_by_room ON todos (room_id) WHERE room_id <> '';
