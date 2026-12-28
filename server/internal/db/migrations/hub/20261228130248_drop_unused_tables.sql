-- Nothing reads these twelve tables: the features they belong to were removed. Two triggers on live tables still wrote
-- to four of them. legacy_schema_migrations stays by the owner's decision of 2026-12-28 (odc_ab153d13e670).
DROP TRIGGER IF EXISTS device_owner_revoked;
DROP TRIGGER IF EXISTS share_manager_removed;
DROP TRIGGER IF EXISTS live_activity_retired_insert;
DROP TRIGGER IF EXISTS live_activity_retired_update;

-- Sharing; a table that others refer to goes after them.
DROP TABLE IF EXISTS owner_bindings;
DROP TABLE IF EXISTS owner_subjects;
DROP TABLE IF EXISTS owner_enrollment_audit;
DROP TABLE IF EXISTS share_machine_authorities;
DROP TABLE IF EXISTS share_manager_routes;

-- The phone app and its pushes.
DROP TABLE IF EXISTS hub_push_sent;
DROP TABLE IF EXISTS live_activities;
DROP TABLE IF EXISTS live_activity_start_budget;
DROP TABLE IF EXISTS lock_tests;
DROP TABLE IF EXISTS phone_tools;
DROP TABLE IF EXISTS phone_write_queue;

-- The import from PostgreSQL.
DROP TABLE IF EXISTS legacy_pg_sequences;
