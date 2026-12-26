ALTER TABLE inbox_deliveries ADD COLUMN rule_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_deliveries ADD COLUMN omitted_count INTEGER NOT NULL DEFAULT 0;

CREATE TABLE inbox_run_attempts (
    rule_id TEXT NOT NULL,
    batch_key TEXT NOT NULL,
    started_at TEXT NOT NULL,
    agent INTEGER NOT NULL,
    cron INTEGER NOT NULL
) STRICT;
CREATE INDEX inbox_run_attempts_rule ON inbox_run_attempts (rule_id, started_at);
CREATE INDEX inbox_run_attempts_agent ON inbox_run_attempts (started_at) WHERE agent = 1;
