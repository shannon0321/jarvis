-- Copies of what session_archives, agent_names, todo_acceptance and todo_stages hold. The tables took over on
-- 2026-12-25; the last build that also wrote the copies ran a day later.
DELETE FROM settings WHERE key IN (
    'sessions.archived',
    'sessions.archived.native',
    'agent.naming.v1',
    'assistant.acceptance',
    'assistant.todo_stages'
);

-- Settings of removed features. No code names them.
DELETE FROM settings WHERE key IN (
    'assistant.later',
    'assistant.leader_reports',
    'assistant.owner_direct',
    'assistant.owner_fence',
    'assistant.quotes',
    'assistant.supervision_batches',
    'assistant.supervision_failed_batches',
    'assistant.supervision_policy',
    'bots.feishu.state',
    'extension_official_market',
    'kb.selection',
    'tasks.trust',
    'workspace_board.settings'
);
