-- The derived role (tool_policy's "extends") an Agent was born with: a2a_create keeps it on the launch, a task Agent on
-- its to-do link. It holds for that session across restarts; an empty one keeps the built-in role.
ALTER TABLE a2a_messages ADD COLUMN assigned_role TEXT NOT NULL DEFAULT '';
ALTER TABLE todo_agents ADD COLUMN assigned_role TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS todo_agents_assigned_role ON todo_agents(machine_id, session_id) WHERE assigned_role <> '';
