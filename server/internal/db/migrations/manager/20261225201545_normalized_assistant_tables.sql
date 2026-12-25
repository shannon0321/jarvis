CREATE TABLE IF NOT EXISTS agent_names (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    record TEXT NOT NULL CHECK (json_type(record) = 'object'),
    PRIMARY KEY (machine_id, session_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS todo_acceptance (
    todo_id TEXT PRIMARY KEY,
    record TEXT NOT NULL CHECK (json_type(record) = 'object'),
    active INTEGER GENERATED ALWAYS AS (
        COALESCE(record->>'$.accepted_at', '') IN ('', '0001-01-01T00:00:00Z')
        OR (record->>'$.by_supervisor' IS TRUE
            AND COALESCE(record->>'$.message_id', '') = ''
            AND record->>'$.no_card' IS NOT TRUE)
    ) VIRTUAL
) STRICT, WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS todo_acceptance_active ON todo_acceptance (todo_id) WHERE active = 1;

CREATE TABLE IF NOT EXISTS todo_stages (
    todo_id TEXT PRIMARY KEY,
    record TEXT NOT NULL CHECK (json_type(record) = 'object')
) STRICT, WITHOUT ROWID;

-- Copy the legacy shape verbatim. The domain still decides whether each row
-- is meaningful, and loading the tables does not schedule any work.
INSERT INTO agent_names (machine_id, session_id, record)
SELECT j.value->>'$.machine', j.value->>'$.session', j.value
FROM settings AS s, json_each(CASE WHEN json_type(s.value) = 'object' THEN s.value END) AS j
WHERE s.key = 'agent.naming.v1' AND j.type = 'object'
  AND j.value->>'$.machine' <> '' AND j.value->>'$.session' <> ''
  AND NOT EXISTS (SELECT 1 FROM agent_names)
ORDER BY (j.key = json_array(j.value->>'$.machine', j.value->>'$.session')) DESC, j.key
ON CONFLICT DO NOTHING;

INSERT INTO todo_acceptance (todo_id, record)
SELECT j.key, j.value
FROM settings AS s, json_each(CASE WHEN json_type(s.value) = 'object' THEN s.value END) AS j
WHERE s.key = 'assistant.acceptance' AND j.type = 'object' AND j.key <> ''
  AND NOT EXISTS (SELECT 1 FROM todo_acceptance)
ON CONFLICT DO NOTHING;

INSERT INTO todo_stages (todo_id, record)
SELECT j.key, j.value
FROM settings AS s, json_each(CASE WHEN json_type(s.value) = 'object' THEN s.value END) AS j
WHERE s.key = 'assistant.todo_stages' AND j.type = 'object' AND j.key <> ''
  AND NOT EXISTS (SELECT 1 FROM todo_stages)
ON CONFLICT DO NOTHING;
