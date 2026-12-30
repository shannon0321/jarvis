CREATE TABLE IF NOT EXISTS room_line_attachments (
    line_id TEXT NOT NULL REFERENCES room_lines(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY (line_id, position)
) STRICT;
