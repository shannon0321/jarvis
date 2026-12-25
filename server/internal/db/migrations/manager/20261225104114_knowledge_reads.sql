-- Which conversations and Agents opened which knowledge pages: one row per session and page, the latest read.
CREATE TABLE IF NOT EXISTS knowledge_reads (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    page TEXT NOT NULL,
    read_at TEXT NOT NULL,
    PRIMARY KEY (machine_id, session_id, page)
) STRICT;

CREATE INDEX IF NOT EXISTS knowledge_reads_read_at ON knowledge_reads (read_at);

-- What each conversation and Agent was told of the owner's standing rules, so a restart does not tell it all again.
CREATE TABLE IF NOT EXISTS knowledge_told (
    session TEXT PRIMARY KEY,
    told TEXT NOT NULL,
    told_at TEXT NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS knowledge_told_told_at ON knowledge_told (told_at);

-- What the owner typed to the main conversation from the app lately: a rule's quote is looked for in it.
CREATE TABLE IF NOT EXISTS knowledge_owner_words (
    said_at TEXT NOT NULL,
    words TEXT NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS knowledge_owner_words_said_at ON knowledge_owner_words (said_at);
