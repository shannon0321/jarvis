-- Nothing reads these thirty tables: the features they belong to were removed. Two triggers on node_sessions still
-- wrote to two of them, session_creation_receipts and session_share_ownership. subscriptions and
-- legacy_schema_migrations stay by the owner's decision of 2026-12-28 (odc_ab153d13e670).
DROP TRIGGER IF EXISTS node_session_creation_insert;
DROP TRIGGER IF EXISTS node_session_creation_update;

-- Sharing; a table that others refer to goes after them.
DROP TABLE IF EXISTS agent_share_creations;
DROP TABLE IF EXISTS agent_share_objects;
DROP TABLE IF EXISTS agent_shares;
DROP TABLE IF EXISTS session_attribution_audit;
DROP TABLE IF EXISTS session_creation_intents;
DROP TABLE IF EXISTS session_creation_receipts;
DROP TABLE IF EXISTS session_share_ownership;
DROP TABLE IF EXISTS share_submission_receipts;

-- Work: Agents' tasks before a2a_messages, estimates, imports, pull requests and boards.
DROP TABLE IF EXISTS a2a_tasks;
DROP TABLE IF EXISTS supervision_decision_outbox;
DROP TABLE IF EXISTS task_estimate_rounds;
DROP TABLE IF EXISTS todo_imports;
DROP TABLE IF EXISTS todo_pr_followups;
DROP TABLE IF EXISTS workspace_board_activity;
DROP TABLE IF EXISTS workspace_board;

-- The assistant's captures, recordings, search and knowledge.
DROP TABLE IF EXISTS assistant_captures;
DROP TABLE IF EXISTS assistant_outside_directions;
DROP TABLE IF EXISTS assistant_search_cursors;
DROP TABLE IF EXISTS assistant_search_items;
DROP TABLE IF EXISTS assistant_space_recordings;
DROP TABLE IF EXISTS kb_entities;

-- Channels, subscriptions' items and urgent calls.
DROP TABLE IF EXISTS channel_outbox_attempts;
DROP TABLE IF EXISTS channel_outbox_messages;
DROP TABLE IF EXISTS channel_threads;
DROP TABLE IF EXISTS channel_adapters;
DROP TABLE IF EXISTS subscription_items;
DROP TABLE IF EXISTS subscription_seen;
DROP TABLE IF EXISTS urgent_calls;

-- The move out of the hub's database and the import from PostgreSQL.
DROP TABLE IF EXISTS manager_moved;
DROP TABLE IF EXISTS legacy_pg_sequences;
