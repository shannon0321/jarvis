"""Publisher observations use only Manager scheduling and membership identities."""
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from deploy import handover_work as work  # noqa: E402


class ManagerWork(unittest.TestCase):
    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.databases = {"manager": Path(home.name) / "manager.sqlite"}
        self.db = sqlite3.connect(self.databases["manager"], isolation_level=None)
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
        self.tasks = [dict(id="routine", at=self.due, enabled=True, prompt="not evidence")]
        self.runs = [dict(id="run-existing", ref_id="routine", due="2030-01-02T14:05:28Z", status="failed")]
        self.save_schedule()
        queued = "2030-01-01T11:00:00.1Z"
        self.linked = "2030-01-01T11:00:00.100000001Z"
        claimed, done = "2030-01-01T11:01:00Z", "2030-01-01T11:02:00.000000000Z"
        for i in range(4):
            closed, todo, plan = i < 2, "todo-" + str(i), "plan-" + str(i)
            after = [] if closed else ["upstream-" + str(i)]
            marker = dict(queued_at=queued, claimed=closed, claimed_at=claimed if closed else None,
                          blockers=after, attempt=1, key="prerequisite")
            task = dict(todo_id=todo, queue=marker)
            self.db.execute("INSERT INTO task_plans VALUES(?,?,?)", (plan, json.dumps([task]), "started"))
            self.db.execute("INSERT INTO todos VALUES(?,?,?,NULL,?,NULL,0)", (todo, plan, done if closed else None, json.dumps(after)))
            if closed:
                self.db.execute("INSERT INTO todo_agents VALUES(?,?,?,?,?,NULL,'spawned','')",
                                (todo, "machine", "worker-" + str(i), self.linked, done))
            seat = "seat-" + str(i)
            self.db.execute("INSERT INTO todos VALUES(?,?,NULL,NULL,'[]','agent',0)", (seat, plan))
            self.db.execute("INSERT INTO todo_agents VALUES(?,?,?,?,NULL,NULL,'leader','')",
                            (seat, "machine", "leader-" + str(i), self.linked))

    def save_schedule(self):
        self.db.executemany("INSERT OR REPLACE INTO settings VALUES(?,?)",
                            [("assistant.tasks", json.dumps(self.tasks)), ("assistant.runs", json.dumps(self.runs))])

    def read(self, route, deadline):
        self.assertEqual(route, "/api/v1/assistant/tasks?manager=assistant")
        return {"tasks": [dict(self.tasks[0], next_run=self.due)]}, {}

    def capture(self):
        return work.capture(self, time.monotonic() + 1)

    def test_closed_originals_are_still_part_of_the_comparison(self):
        initial = self.capture()
        self.assertEqual([(bool(q["done_at"]), q["claimed"]) for q in initial["queue"]],
                         [(True, 1), (True, 1), (False, 0), (False, 0)])
        self.assertEqual(len(initial["links"]), 4)
        self.assertEqual(initial["claims"], [])
        self.assertNotIn("not evidence", json.dumps(initial))
        work.ready(initial, 0)
        self.db.execute("UPDATE todos SET done_at=NULL,reopened_at='2030-01-01T12:00:00Z' WHERE id='todo-0'")
        reopened = self.capture()
        self.assertIn("queue", work.changes(initial, reopened))
        with self.assertRaisesRegex(ValueError, "claim"):
            work.ready(reopened, 0)
        self.db.execute("UPDATE todos SET done_at='2030-01-01T13:00:00Z' WHERE id='todo-0'")
        with self.assertRaisesRegex(ValueError, "claim"):
            work.ready(self.capture(), 0)

    def test_original_assignment_and_reached_since_are_required(self):
        row = self.db.execute("SELECT * FROM todo_agents WHERE todo_id='todo-1'").fetchone()
        for clause in ("linked_at='2030-01-01T11:00:00.100000000Z'", "source='space'",
                       "start_error='failed'", "released_at=NULL"):
            with self.subTest(clause=clause):
                self.db.execute("UPDATE todo_agents SET " + clause + " WHERE todo_id='todo-1'")
                with self.assertRaisesRegex(ValueError, "claim"):
                    work.ready(self.capture(), 0)
                self.db.execute("INSERT OR REPLACE INTO todo_agents VALUES(?,?,?,?,?,?,?,?)", row)
        self.db.execute("UPDATE todos SET plan_id='transferred' WHERE id='todo-1'")
        with self.assertRaisesRegex(ValueError, "claim"):
            work.ready(self.capture(), 0)

    def test_closed_but_unresolved_seat_and_prepared_launch_veto(self):
        original = self.capture()
        for key, data in (("seat:todo-0", dict(agent=dict(machine_id="machine", session_id="late"), plan_id="plan-0")),
                          ("launch", dict(state="prepared", machine="machine", logical_id="logical")),
                          ("launch", dict(state="ready", machine="machine", logical_id="logical"))):
            self.db.execute("INSERT INTO supervision_session_bindings VALUES(?,?,?)", (key, "todo-0", json.dumps(data)))
            observed = self.capture()
            self.assertEqual(work.changes(original, observed), ["claims"])
            self.assertEqual(observed["claims"][0][:2], [key, "todo-0"])
            with self.assertRaisesRegex(ValueError, "claim"):
                work.ready(observed, 0)
            self.db.execute("DELETE FROM supervision_session_bindings WHERE launch_id=?", (key,))

    def test_retry_run_and_leader_drift_keep_the_original_ids(self):
        before = self.capture()
        self.runs[0]["retry_at"] = "2030-01-02T14:08:28Z"
        self.save_schedule()
        with self.assertRaisesRegex(ValueError, "overlaps"):
            work.ready(self.capture(), 1893593400)
        self.runs[0].pop("retry_at")
        self.runs[0].update(id="another-run", phase="starting")
        self.save_schedule()
        self.assertEqual(work.changes(before, self.capture()), ["runs"])
        self.assertEqual(before["runs"][0][0], "run-existing")
        with self.assertRaisesRegex(ValueError, "scheduled"):
            work.ready(self.capture(), 0)
        self.runs[0].pop("phase")
        self.save_schedule()
        self.db.execute("UPDATE todo_agents SET session_id='leader-1' WHERE todo_id='seat-0'")
        with self.assertRaisesRegex(ValueError, "supervisor"):
            work.ready(self.capture(), 0)
