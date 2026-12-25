ALTER TABLE todo_supervision ADD COLUMN auto_supervisor INTEGER
    CHECK (auto_supervisor IS NULL OR auto_supervisor IN (0, 1));
