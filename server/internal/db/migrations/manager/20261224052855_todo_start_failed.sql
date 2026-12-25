-- A to-do whose Agent did not start is open and says when its start failed. It used to be stored done.
ALTER TABLE todos ADD COLUMN start_failed_at TEXT;
UPDATE todos SET start_failed_at = done_at, done_at = NULL
	WHERE start_error <> '' AND done_at IS NOT NULL AND done_by = '';
