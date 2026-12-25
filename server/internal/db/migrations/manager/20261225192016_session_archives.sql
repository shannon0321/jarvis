CREATE TABLE IF NOT EXISTS session_archives (
    machine_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    archived INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0, 1)),
    explicit_restore INTEGER NOT NULL DEFAULT 0 CHECK (explicit_restore IN (0, 1)),
    changed_at TEXT,
    closed_at TEXT,
    forced_wait_status TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    cwd TEXT NOT NULL DEFAULT '',
    workspace_cwd TEXT NOT NULL DEFAULT '',
    repo_root TEXT NOT NULL DEFAULT '',
    worktree TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    agent TEXT NOT NULL DEFAULT '',
    agent_label TEXT NOT NULL DEFAULT '',
    agent_name TEXT NOT NULL DEFAULT '',
    agent_surface TEXT NOT NULL DEFAULT '',
    launcher TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    source_kind TEXT NOT NULL DEFAULT '',
    source_thread_id TEXT NOT NULL DEFAULT '',
    source_instance_id TEXT NOT NULL DEFAULT '',
    parent_thread_id TEXT NOT NULL DEFAULT '',
    parent_session_id TEXT NOT NULL DEFAULT '',
    root_session_id TEXT NOT NULL DEFAULT '',
    stop_cause TEXT NOT NULL DEFAULT '',
    started_by_persona INTEGER NOT NULL DEFAULT 0 CHECK (started_by_persona IN (0, 1)),
    is_subagent INTEGER NOT NULL DEFAULT 0 CHECK (is_subagent IN (0, 1)),
    terminal INTEGER NOT NULL DEFAULT 0 CHECK (terminal IN (0, 1)),
    last_text TEXT NOT NULL DEFAULT '' CHECK (length(last_text) <= 180),
    aliases TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(aliases) AND json_type(aliases) = 'array'),
    session_updated_at TEXT,
    native_archived INTEGER NOT NULL DEFAULT 0 CHECK (native_archived IN (0, 1)),
    native_state TEXT NOT NULL DEFAULT '',
    native_error TEXT NOT NULL DEFAULT '',
    native_via TEXT NOT NULL DEFAULT '',
    native_updated_at TEXT,
    native_tries INTEGER NOT NULL DEFAULT 0,
    native_blocked_owner TEXT CHECK (json_valid(native_blocked_owner) AND json_type(native_blocked_owner) = 'object'),
    native_legacy INTEGER NOT NULL DEFAULT 0 CHECK (native_legacy IN (0, 1)),
    PRIMARY KEY (machine_id, session_id)
) STRICT;

CREATE INDEX IF NOT EXISTS session_archives_native_work ON session_archives (machine_id, session_id)
WHERE native_state <> ''
  AND (native_state = 'pending' OR native_blocked_owner IS NOT NULL OR (changed_at IS NOT NULL AND archived <> native_archived));

WITH legacy AS (
    SELECT MAX(CASE WHEN settings.key = 'sessions.archived' THEN item.value END) AS visibility,
           MAX(CASE WHEN settings.key = 'sessions.archived.native' THEN item.value END) AS native
    FROM settings, json_each(CASE WHEN json_type(settings.value) = 'object' THEN settings.value END) AS item
    WHERE settings.key IN ('sessions.archived', 'sessions.archived.native')
      AND item.type = 'object'
      AND NOT EXISTS (SELECT 1 FROM session_archives)
    GROUP BY item.key
), records AS (
    SELECT visibility, visibility -> '$.session' AS session, native FROM legacy
), identified AS (
    SELECT visibility, session, native,
           COALESCE(NULLIF(session ->> '$.machine_id', ''), native ->> '$.machine_id') AS machine_id,
           COALESCE(NULLIF(session ->> '$.session_id', ''), native ->> '$.session_id') AS session_id
    FROM records
)
INSERT INTO session_archives (
    machine_id, session_id, archived, explicit_restore, changed_at, closed_at, forced_wait_status,
    title,
    cwd,
    workspace_cwd,
    repo_root,
    worktree,
    branch,
    agent,
    agent_label,
    agent_name,
    agent_surface,
    launcher,
    model,
    effort,
    source_kind,
    source_thread_id,
    source_instance_id,
    parent_thread_id,
    parent_session_id,
    root_session_id,
    stop_cause,
    started_by_persona,
    is_subagent,
    terminal,
    last_text,
    aliases,
    session_updated_at,
    native_archived, native_state, native_error, native_via, native_updated_at, native_tries, native_blocked_owner
)
SELECT
    machine_id,
    session_id,
    COALESCE(visibility ->> '$.archived', 0),
    COALESCE(visibility ->> '$.explicit_restore', 0),
    NULLIF(visibility ->> '$.changed_at', ''),
    NULLIF(visibility ->> '$.closed_at', ''),
    COALESCE(visibility ->> '$.forced_wait_status', ''),
    COALESCE(session ->> '$.title', ''),
    COALESCE(session ->> '$.cwd', ''),
    COALESCE(session ->> '$.workspace_cwd', ''),
    COALESCE(session ->> '$.repo_root', ''),
    COALESCE(session ->> '$.worktree', ''),
    COALESCE(session ->> '$.branch', ''),
    COALESCE(session ->> '$.agent', ''),
    COALESCE(session ->> '$.agent_label', ''),
    COALESCE(session ->> '$.agent_name', ''),
    COALESCE(session ->> '$.agent_surface', ''),
    COALESCE(session ->> '$.launcher', ''),
    COALESCE(session ->> '$.model', ''),
    COALESCE(session ->> '$.effort', ''),
    COALESCE(session ->> '$.source_kind', ''),
    COALESCE(session ->> '$.source_thread_id', ''),
    COALESCE(session ->> '$.source_instance_id', ''),
    COALESCE(session ->> '$.parent_thread_id', ''),
    COALESCE(session ->> '$.parent_session_id', ''),
    COALESCE(session ->> '$.root_session_id', ''),
    COALESCE(session ->> '$.capabilities.stop_cause', ''),
    COALESCE(session ->> '$.started_by_persona', 0),
    COALESCE(session ->> '$.is_subagent', 0),
    COALESCE(session ->> '$.capabilities.terminal', 0),
    substr(COALESCE(session ->> '$.last_text', ''), 1, 180),
    COALESCE(session ->> '$.aliases', '[]'),
    NULLIF(session ->> '$.updated_at', ''),
    COALESCE(native ->> '$.archived', 0),
    COALESCE(native ->> '$.state', ''),
    COALESCE(native ->> '$.error', ''),
    COALESCE(native ->> '$.via', ''),
    NULLIF(native ->> '$.at', ''),
    COALESCE(native ->> '$.tries', 0),
    native ->> '$.blocked'
FROM identified
WHERE machine_id <> '' AND session_id <> ''
ORDER BY MAX(COALESCE(persona_time(NULLIF(visibility ->> '$.changed_at', '')), ''),
             COALESCE(persona_time(NULLIF(native ->> '$.at', '')), '')) DESC
ON CONFLICT (machine_id, session_id) DO NOTHING;
