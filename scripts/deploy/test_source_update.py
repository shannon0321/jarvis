"""Focused unit tests for source_update Manager work_drift reconciliation across release."""
import contextlib
import io
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from deploy import handover_work, source_update as update  # noqa: E402


class ManagerWorkDriftReconciliation(unittest.TestCase):
    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.root = Path(home.name)
        (self.root / "releases/hub").mkdir(parents=True)
        self.db_path = self.root / "manager.sqlite"
        self.db = sqlite3.connect(self.db_path, isolation_level=None)
        self.addCleanup(self.db.close)
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.executescript("""
            CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT);
            CREATE TABLE todos(id TEXT PRIMARY KEY, plan_id, done_at, reopened_at, after_ids,
                               supervisor_choice, require_accepted_after);
            CREATE TABLE todo_agents(todo_id, machine_id, session_id, linked_at, released_at, dismissed_at,
                                     source, start_error, PRIMARY KEY(todo_id,machine_id,session_id));
            CREATE TABLE task_plans(id TEXT PRIMARY KEY, tasks, state);
            CREATE TABLE supervision_session_bindings(launch_id TEXT PRIMARY KEY, todo_id, binding);
        """)
        self.due = "2030-01-02T15:05:28Z"
        self.db.executemany(
            "INSERT INTO settings VALUES(?,?)",
            [
                ("assistant.tasks", json.dumps([dict(id="routine", at=self.due, enabled=True)])),
                ("assistant.runs", json.dumps([])),
            ],
        )
        linked = "2030-01-01T11:00:00.100000001Z"
        for tid, sid in (("todo-keep", "worker-1"), ("todo-close", "worker-2")):
            self.db.execute("INSERT INTO todos VALUES(?,NULL,NULL,NULL,'[]',NULL,0)", (tid,))
            self.db.execute(
                "INSERT INTO todo_agents VALUES(?,?,?,?,NULL,NULL,'spawned','')",
                (tid, "local", sid, linked),
            )

        self.origin = self._generation("old")
        self.target = self._generation("next")
        self.live = update.Live(self.root, {}, {"manager": self.db_path})
        self.executor = update.Executor(self.root, self.live)
        self.revision = 3
        self.joined = dict(version="next", since="next-join-1", online=True, builtin=True, deploy="service")
        self.receipt = dict(attempt="review-1", trace_id="trace-review", session_id="sup-1", state="held")
        self.on_release = None
        self.released_hook_ran = False
        self.executor.state = dict(
            epoch=68,
            active=self.origin,
            migration=dict(
                origin=self.origin,
                target=self.target,
                original_previous=None,
                local="local",
                peers={},
                hub=self.target["roles"]["hub"],
                rollback=False,
            ),
            pending=dict(
                epoch=68,
                phase="verifying",
                candidate=self.target,
                changed=["manager"],
                machines=["local"],
                local_machines=["local"],
                local_node="local",
                resident=dict(manager="assistant", uid="uid-local", version="old"),
                manager_drain=dict(
                    resident_generation="host-1",
                    manager_connection="conn-old",
                    version="old",
                    receipts=[dict(self.receipt)],
                ),
                manager_watch="conn-old",
                watch_armed=True,
                manager_peers={},
                peers_revision=self.revision,
                handover_by=int((time.time() + 18) * 1000),
            ),
        )
        self.executor.persist()
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(patch.object(self.live, "read", side_effect=self._read))
        stack.enter_context(patch.object(update, "control", side_effect=self._control))
        stack.enter_context(contextlib.redirect_stdout(io.StringIO()))

    @staticmethod
    def _generation(version):
        return dict(
            commit=version,
            tree=version + "-tree",
            managed=True,
            admission=True,
            min_schema_version={"hub": 1, "manager": 1},
            roles=dict(
                hub=dict(path="bin/persona-hub", version=version, built_from=version),
                manager=dict(path="bin/persona-manager", version=version, built_from=version),
                node=dict(path="bin/personad", version=version, built_from=version),
                web=dict(path="web"),
            ),
        )

    def _read(self, path, deadline):
        pending = self.executor.state["pending"]
        if path.startswith("/api/v1/assistant/tasks"):
            return {"tasks": [dict(id="routine", at=self.due, enabled=True, next_run=self.due)]}, {}
        if path == "/api/v1/managers":
            return {"managers": [dict(self.joined)]}, {}
        if path == "/api/v1/health?source_probe=1":
            released = "manager_release" in pending
            return dict(
                ok=True,
                version=self.target["roles"]["hub"]["version"],
                commit=self.target["roles"]["hub"]["built_from"],
                hub_schema=1,
                source_update=dict(
                    epoch=pending["epoch"],
                    phase=pending["phase"],
                    commit=(self.target if pending["phase"] == "verifying" else self.origin)["commit"],
                ),
                source_admission=dict(
                    epoch=pending["epoch"],
                    version=self.joined["version"],
                    since=self.joined["since"],
                ),
                source_inventory={"local": "old"},
                source_peers_complete=True,
                source_peers_revision=self.revision,
                source_peers={"local": dict(version="old", manager_id="assistant")},
                source_peer_epoch=pending["epoch"],
                source_peer_violations={},
                source_clients=dict(
                    epoch=pending["epoch"],
                    held=not released,
                    in_flight=0,
                    anonymous_waiting=0,
                    inventory_complete=True,
                    waiting=[],
                    receipts=[],
                ),
            ), {}
        self.fail(f"unexpected read: {path}")

    def _control(self, path, request, deadline):
        self.assertEqual(request, {"kind": "ping"})
        pending = json.loads(self.executor.receipt.read_bytes())["pending"]
        conn = "conn-next" if pending["phase"] == "verifying" else "conn-restored"
        released = pending.get("manager_release") == dict(
            resident_generation="host-1",
            manager_connection=conn,
        )
        if released and not self.released_hook_ran:
            self.released_hook_ran = True
            if self.on_release is not None:
                self.on_release()
            self.receipt["state"] = "completed"
        return dict(
            ok=True,
            program="personad",
            version="old",
            machine_id="local",
            machine_uid="uid-local",
            resident_generation="host-1",
            manager_connection=conn,
            manager_drain_epoch=pending["epoch"],
            settled=pending.get("resident_settled", False) and released,
            manager_drain=dict(
                epoch=pending["epoch"],
                phase=pending["phase"],
                released=released,
                inventory_complete=True,
                receipts=[dict(self.receipt)],
            ),
        )

    def test_released_held_tool_closing_todo_link_does_not_flag_work_drift(self):
        pending = self.executor.state["pending"]
        deadline = time.monotonic() + 5
        self.executor.observe_work(pending, "pre_watch", deadline)
        self.assertEqual(len(pending["manager_work"]["links"]), 2)

        def close_todo_via_released_task_review():
            self.db.execute("UPDATE todos SET done_at='2030-01-01T12:00:00Z' WHERE id='todo-close'")

        self.on_release = close_todo_via_released_task_review
        self.executor.reconcile(self.target, pending, self.joined, deadline)

        self.assertTrue(self.released_hook_ran)
        self.assertEqual(pending["manager_drain"]["receipts"][0]["state"], "completed")
        self.assertTrue(pending["resident_settled"])
        self.assertEqual(len(handover_work.capture(self.live, time.monotonic() + 5)["links"]), 1)
        self.assertNotIn("work_drift", self.executor.state["migration"])

        self.executor.accept(self.target)
        self.executor.finish_migration()
        self.assertEqual(self.executor.state["active"], self.target)
        self.assertNotIn("work_drift", self.executor.state)
        self.assertNotIn("pending", self.executor.state)
        self.assertNotIn("migration", self.executor.state)

    def test_pre_release_unexpected_link_loss_rejects_and_records_work_drift(self):
        pending = self.executor.state["pending"]
        deadline = time.monotonic() + 5
        self.executor.observe_work(pending, "pre_watch", deadline)
        self.assertEqual(len(pending["manager_work"]["links"]), 2)

        # Simulate genuine unexpected link loss/corruption before manager_release.
        self.db.execute("DELETE FROM todo_agents WHERE todo_id='todo-close'")

        with self.assertRaisesRegex(ValueError, "Manager work changed before release"):
            self.executor.reconcile(self.target, pending, self.joined, deadline)

        self.assertFalse(self.released_hook_ran)
        self.assertNotIn("manager_release", pending)
        drift = self.executor.state["migration"]["work_drift"]
        self.assertEqual(len(drift["original"]["links"]), 2)
        self.assertEqual(len(drift["observations"]), 1)
        self.assertEqual(drift["observations"][0]["phase"], "verifying")
        self.assertEqual(drift["observations"][0]["point"], "rejoined")
        self.assertEqual(len(drift["observations"][0]["changed"]["links"]), 1)

        # Finalizing migration after withdrawal must preserve work_drift and fail loudly.
        self.executor.state.pop("pending")
        self.executor.state["active"] = self.origin
        self.executor.persist()
        with patch.object(self.executor, "activate"):
            with self.assertRaisesRegex(RuntimeError, "Manager work changed; reconcile the recorded original identities"):
                self.executor.finish_migration()
        self.assertEqual(self.executor.state["work_drift"], drift)

    def test_pre_release_todo_closure_while_fenced_still_flags_work_drift(self):
        pending = self.executor.state["pending"]
        deadline = time.monotonic() + 5
        self.executor.observe_work(pending, "pre_watch", deadline)

        # Even a normal todos.done_at transition is drift if it occurs while fenced before release.
        self.db.execute("UPDATE todos SET done_at='2030-01-01T12:00:00Z' WHERE id='todo-close'")

        with self.assertRaisesRegex(ValueError, "Manager work changed before release"):
            self.executor.reconcile(self.target, pending, self.joined, deadline)

        self.assertFalse(self.released_hook_ran)
        self.assertNotIn("manager_release", pending)
        self.assertIn("work_drift", self.executor.state["migration"])

    def test_rollback_with_released_held_tool_closing_todo_does_not_add_false_work_drift(self):
        pending = self.executor.state["pending"]
        deadline = time.monotonic() + 5
        self.executor.observe_work(pending, "pre_watch", deadline)

        # Switch to a clean rollback (no pre-release drift) where releasing the held tool
        # on the restored old Manager legitimately closes todo-close.
        pending["phase"] = "reverting"
        self.joined = dict(version="old", since="old-join-2", online=True, builtin=True, deploy="service")
        self.executor.persist()
        self.executor.observe_work(pending, "pre_withdrawal", deadline)
        self.assertNotIn("work_drift", self.executor.state["migration"])

        def close_todo_on_restored_manager():
            self.db.execute("UPDATE todos SET done_at='2030-01-01T12:00:00Z' WHERE id='todo-close'")

        self.on_release = close_todo_on_restored_manager
        bridge_active = dict(self.origin, roles=dict(self.origin["roles"], hub=self.target["roles"]["hub"]))
        self.executor.reconcile(bridge_active, pending, self.joined, deadline)

        self.assertTrue(self.released_hook_ran)
        self.assertTrue(pending["resident_settled"])
        self.assertNotIn("work_drift", self.executor.state["migration"])


if __name__ == "__main__":
    unittest.main()
