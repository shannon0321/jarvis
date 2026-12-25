ALTER TABLE todo_supervision ADD COLUMN control_epoch TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(control_epoch));
