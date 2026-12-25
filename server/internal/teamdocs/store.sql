CREATE TABLE IF NOT EXISTS teamdocs_members (
    project text NOT NULL,
    member text NOT NULL,
    role text NOT NULL CHECK (role IN ('reader', 'writer', 'approver')),
    token_hash BLOB NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    PRIMARY KEY (project, member)
) STRICT;

CREATE TABLE IF NOT EXISTS teamdocs_heads (
    project text NOT NULL,
    document text NOT NULL,
    head INTEGER NOT NULL CHECK (head >= 0),
    PRIMARY KEY (project, document)
) STRICT;

CREATE TABLE IF NOT EXISTS teamdocs_revisions (
    project text NOT NULL,
    document text NOT NULL,
    revision INTEGER NOT NULL CHECK (revision > 0),
    content BLOB NOT NULL,
    sha256 text NOT NULL,
    author text NOT NULL,
    approved_by text,
    approved_at TEXT,
    PRIMARY KEY (project, document, revision),
    FOREIGN KEY (project, document) REFERENCES teamdocs_heads (project, document)
) STRICT;

CREATE INDEX IF NOT EXISTS teamdocs_approved_revision
    ON teamdocs_revisions (project, document, revision DESC) WHERE approved_by IS NOT NULL;
