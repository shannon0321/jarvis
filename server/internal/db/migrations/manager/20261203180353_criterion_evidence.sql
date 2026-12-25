ALTER TABLE todo_supervision ADD COLUMN criterion_evidence TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(criterion_evidence) AND json_type(criterion_evidence) = 'array');
